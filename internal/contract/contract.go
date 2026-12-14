// Package contract checks traced requests and responses against the
// operation's OpenAPI definition. It only reports: nothing it finds changes
// what go-virtual answers.
package contract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"

	"github.com/prasenjit/go-virtual/internal/models"
)

// MaxIssues caps the issues kept for one request; one more issue then says
// how many were left out.
const MaxIssues = 50

// Checker checks requests and responses against specs. It keeps each spec's
// loaded document until the spec's revision changes. It is safe for
// concurrent use.
type Checker struct {
	mu   sync.Mutex
	docs map[string]loadedDoc // by spec ID
}

type loadedDoc struct {
	rev int64
	doc *openapi3.T
	err error
}

// NewChecker returns a Checker with nothing loaded.
func NewChecker() *Checker {
	return &Checker{docs: map[string]loadedDoc{}}
}

// options are the validation options: collect every issue, report status
// codes the operation does not declare, change nothing in the request, and
// accept any credentials (a mock rarely sees real ones, and the engine does
// not enforce them).
func options() *openapi3filter.Options {
	return &openapi3filter.Options{
		MultiError:            true,
		IncludeResponseStatus: true,
		SkipSettingDefaults:   true,
		AuthenticationFunc:    openapi3filter.NoopAuthenticationFunc,
	}
}

// Check validates the request recorded in tr and, when checkResponse is set,
// the response, against op in spec. It never fails: a spec that cannot be
// loaded is reported in the result's Error.
func (c *Checker) Check(ctx context.Context, spec *models.Spec, op *models.Operation, tr *models.Trace, checkResponse bool) *models.SchemaCheck {
	result := &models.SchemaCheck{Request: true, Response: checkResponse, Issues: []models.SchemaIssue{}}
	doc, err := c.document(spec)
	if err != nil {
		result.Error = "the spec could not be loaded for validation: " + err.Error()
		return result
	}
	route, err := findRoute(doc, op)
	if err != nil {
		result.Error = err.Error()
		return result
	}

	req, err := rebuildRequest(tr.Request)
	if err != nil {
		result.Error = "the traced request could not be rebuilt: " + err.Error()
		return result
	}
	reqInput := &openapi3filter.RequestValidationInput{
		Request:    req,
		PathParams: pathParams(op.FullPath, tr.Request.Path),
		Route:      route,
		Options:    options(),
	}
	var issues []models.SchemaIssue
	if err := openapi3filter.ValidateRequest(ctx, reqInput); err != nil {
		issues = append(issues, issuesOf(models.SchemaIssueRequest, err)...)
	}

	if checkResponse {
		// The request body was read by ValidateRequest; the response check
		// only needs the route and options from the request input.
		respInput := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqInput,
			Status:                 tr.Response.StatusCode,
			Header:                 http.Header(tr.Response.Headers),
			Options:                options(),
		}
		respInput.SetBodyBytes([]byte(tr.Response.Body))
		if err := openapi3filter.ValidateResponse(ctx, respInput); err != nil {
			issues = append(issues, issuesOf(models.SchemaIssueResponse, err)...)
		}
	}

	if len(issues) > MaxIssues {
		more := len(issues) - MaxIssues
		issues = append(issues[:MaxIssues], models.SchemaIssue{In: issues[MaxIssues].In, Message: fmt.Sprintf("and %d more", more)})
	}
	result.Issues = append(result.Issues, issues...)
	return result
}

// Forget drops the loaded documents of specs that are not in keep, so
// deleted specs do not stay in memory.
func (c *Checker) Forget(keep map[string]bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.docs {
		if !keep[id] {
			delete(c.docs, id)
		}
	}
}

// document returns spec's loaded OpenAPI document, loading it again when the
// spec's revision changed.
func (c *Checker) document(spec *models.Spec) (*openapi3.T, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d, ok := c.docs[spec.ID]; ok && d.rev == spec.Rev {
		return d.doc, d.err
	}
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromData([]byte(spec.Content))
	c.docs[spec.ID] = loadedDoc{rev: spec.Rev, doc: doc, err: err}
	return doc, err
}

func findRoute(doc *openapi3.T, op *models.Operation) (*routers.Route, error) {
	item := doc.Paths.Find(op.Path)
	if item == nil {
		return nil, fmt.Errorf("the spec has no path %s", op.Path)
	}
	o := item.GetOperation(strings.ToUpper(op.Method))
	if o == nil {
		return nil, fmt.Errorf("the spec has no %s %s", strings.ToUpper(op.Method), op.Path)
	}
	return &routers.Route{Spec: doc, Path: op.Path, PathItem: item, Method: strings.ToUpper(op.Method), Operation: o}, nil
}

func rebuildRequest(tr models.TraceRequest) (*http.Request, error) {
	u, err := url.Parse(tr.URL)
	if err != nil {
		return nil, err
	}
	req := &http.Request{
		Method:        tr.Method,
		URL:           u,
		Header:        http.Header(tr.Headers).Clone(),
		Body:          io.NopCloser(bytes.NewReader([]byte(tr.Body))),
		ContentLength: int64(len(tr.Body)),
	}
	if req.Header == nil {
		req.Header = http.Header{}
	}
	return req, nil
}

// pathParams reads the values of template's {params} from path. Both are
// full paths, base path included.
func pathParams(template, path string) map[string]string {
	ts := strings.Split(strings.Trim(template, "/"), "/")
	ps := strings.Split(strings.Trim(path, "/"), "/")
	out := map[string]string{}
	if len(ts) != len(ps) {
		return out
	}
	for i, seg := range ts {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			out[strings.Trim(seg, "{}")] = ps[i]
		}
	}
	return out
}

// issuesOf turns a validation error into issues. It looks at the error's
// own type before unwrapping it: a request or response error wraps a
// multi-error of schema errors, and unwrapping first would lose where they
// were found.
func issuesOf(in string, err error) []models.SchemaIssue {
	switch e := err.(type) {
	case openapi3.MultiError:
		var out []models.SchemaIssue
		for _, x := range e {
			out = append(out, issuesOf(in, x)...)
		}
		return out

	case *openapi3filter.RequestError:
		location := "request"
		switch {
		case e.Parameter != nil:
			location = e.Parameter.In + "." + e.Parameter.Name
		case e.RequestBody != nil:
			location = "body"
		}
		return withSchemaErrors(in, location, e.Reason, e.Err)

	case *openapi3filter.ResponseError:
		location := "body"
		switch {
		case e.Reason == "status is not supported":
			return []models.SchemaIssue{{In: in, Location: "status", Message: "status " + statusOf(e) + " is not declared for this operation"}}
		case strings.Contains(e.Reason, "Content-Type"):
			location = "header.Content-Type"
		case strings.HasPrefix(e.Reason, "response header "):
			location = "header." + strings.Fields(strings.TrimPrefix(e.Reason, "response header "))[0]
		}
		return withSchemaErrors(in, location, e.Reason, e.Err)

	case *openapi3.SchemaError:
		return withSchemaErrors(in, "", "", e)
	}
	if schemaErrs := schemaErrors(err); len(schemaErrs) > 0 {
		return withSchemaErrors(in, "", "", err)
	}
	return []models.SchemaIssue{{In: in, Message: err.Error()}}
}

func statusOf(err *openapi3filter.ResponseError) string {
	if err.Input != nil {
		return fmt.Sprint(err.Input.Status)
	}
	return "?"
}

// withSchemaErrors makes one issue per schema error under err, at location
// plus the error's JSON pointer, or one issue with reason when there are
// none.
func withSchemaErrors(in, location, reason string, err error) []models.SchemaIssue {
	schemaErrs := schemaErrors(err)
	if len(schemaErrs) == 0 {
		msg := reason
		if err != nil {
			if text := valueFree(err); !strings.Contains(reason, text) {
				if msg != "" {
					msg += ": "
				}
				msg += text
			}
		}
		return []models.SchemaIssue{{In: in, Location: location, Message: msg}}
	}
	out := make([]models.SchemaIssue, 0, len(schemaErrs))
	for _, se := range schemaErrs {
		loc := location
		if p := se.JSONPointer(); len(p) > 0 {
			loc = strings.TrimPrefix(loc+"/"+strings.Join(p, "/"), "/")
		}
		msg := se.Reason
		if msg == "" {
			msg = se.Error()
		}
		out = append(out, models.SchemaIssue{In: in, Location: loc, Message: msg})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Location < out[j].Location })
	return out
}

// valueFree describes err without the value that caused it, so issues can
// go to the log: a parameter that does not parse is reported by a
// ParseError, whose text starts with the raw value.
func valueFree(err error) string {
	var pe *openapi3filter.ParseError
	if !errors.As(err, &pe) {
		return err.Error()
	}
	return parseErrorText(pe)
}

func parseErrorText(pe *openapi3filter.ParseError) string {
	var parts []string
	if pe.Reason != "" {
		parts = append(parts, pe.Reason)
	}
	var numErr *strconv.NumError
	switch c := pe.Cause.(type) {
	case nil:
	case *openapi3filter.ParseError:
		if text := parseErrorText(c); text != "" {
			parts = append(parts, text)
		}
	default:
		switch text := c.Error(); {
		case errors.As(c, &numErr):
			parts = append(parts, numErr.Err.Error())
		case pe.Value != nil && strings.Contains(text, fmt.Sprint(pe.Value)):
			// The cause quotes the value too: the reason has to do.
		default:
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return "value could not be parsed"
	}
	return strings.Join(parts, ": ")
}

// schemaErrors finds the schema errors in err, looking inside multi-errors.
func schemaErrors(err error) []*openapi3.SchemaError {
	if err == nil {
		return nil
	}
	switch e := err.(type) {
	case openapi3.MultiError:
		var out []*openapi3.SchemaError
		for _, x := range e {
			out = append(out, schemaErrors(x)...)
		}
		return out
	case *openapi3.SchemaError:
		return []*openapi3.SchemaError{e}
	}
	if inner := errors.Unwrap(err); inner != nil {
		return schemaErrors(inner)
	}
	return nil
}
