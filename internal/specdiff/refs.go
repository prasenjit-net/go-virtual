package specdiff

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/parser"
)

// WarningKind says what a warning is about.
type WarningKind string

const (
	// WarnStaleParamRef: configuration still uses a path parameter that the
	// operation renamed. RewritePathParams can fix it.
	WarnStaleParamRef WarningKind = "staleParamRef"
	// WarnRemovedInput: configuration uses a path, query or header parameter
	// or a body field that the operation declared and no longer does.
	WarnRemovedInput WarningKind = "removedInput"
	// WarnRecordedPathChanged: recorded responses move to an operation with
	// a different method or path. Their request signature includes the path,
	// so they may stop matching.
	WarnRecordedPathChanged WarningKind = "recordedPathChanged"
	// WarnStatusCodeRemoved: a collection response renders a status code (or
	// a named example) that the operation no longer declares, so it loses its
	// spec template.
	WarnStatusCodeRemoved WarningKind = "statusCodeRemoved"
	// WarnServerURLChanged: the content's server URL changed. The spec's
	// backend URI is never changed by a re-import.
	WarnServerURLChanged WarningKind = "serverUrlChanged"
)

// RefType says where a reference is.
type RefType string

const (
	RefResponseCondition  RefType = "responseCondition"   // a response's conditions or condition tree
	RefResponseTemplate   RefType = "responseTemplate"    // a response's body or headers (text match)
	RefCollectionResponse RefType = "collectionResponse"  // a collection response's bindings
	RefCollectionMapping  RefType = "collectionMapping"   // a collection mapping's rules
	RefValidationRule     RefType = "validationRule"      // a validation rule's tree or outcomes
	RefSignatureConfig    RefType = "signatureConfig"     // the operation's signature config
	RefModePolicy         RefType = "modePolicy"          // the spec's AI or proxy conditions
	RefRecordedResponse   RefType = "recordedResponse"    // a recorded response
	RefStateBinding       RefType = "stateMachineBinding" // a state machine binding's rules or when tree
)

// ConfigRef names one piece of configuration a warning is about.
type ConfigRef struct {
	Type RefType `json:"type"`
	ID   string  `json:"id"`
	Name string  `json:"name,omitempty"`
	// ResponseID is the response a response-level mapping belongs to.
	ResponseID string `json:"responseId,omitempty"`
	// Spec marks spec-level configuration, shared by every operation of the
	// spec. RewritePathParams never changes it.
	Spec bool `json:"spec,omitempty"`
}

// Warning is something a re-import may break. Warnings never block it.
type Warning struct {
	// Operation is "METHOD path" of the operation in the new content; empty
	// for a warning about the whole spec.
	Operation string `json:"operation,omitempty"`
	// NewID is that operation's ID.
	NewID   string      `json:"newId,omitempty"`
	Kind    WarningKind `json:"kind"`
	Message string      `json:"message"`
	// Source and Param name the input a reference warning is about: Source
	// is path, query, header or body; Param the old name.
	Source string `json:"source,omitempty"`
	Param  string `json:"param,omitempty"`
	// RenamedTo is the new name of a renamed path parameter.
	RenamedTo string      `json:"renamedTo,omitempty"`
	Refs      []ConfigRef `json:"refs,omitempty"`
}

// Config is the configuration attached to one operation.
type Config struct {
	Responses []*models.ResponseConfig
	// Mappings are the operation's and its responses' collection mappings.
	Mappings    []*models.CollectionMapping
	Validations []*models.ValidationRule
	Settings    *models.OperationSettings // nil when there are none
	// StateBindings are the operation's and its responses' state machine
	// bindings.
	StateBindings []*models.StateMachineBinding
}

// SpecConfig is the spec-level configuration, which every operation sees.
type SpecConfig struct {
	ModePolicy    models.ModePolicy
	Mappings      []*models.CollectionMapping
	Validations   []*models.ValidationRule
	StateBindings []*models.StateMachineBinding
}

// WarningInput is what Plan.Warnings reads besides the plan.
type WarningInput struct {
	// Config returns the configuration attached to an operation ID.
	Config func(opID string) Config
	Spec   SpecConfig
	// OldResponses and NewResponses are parser.DeclaredResponses of the
	// current and the new content. Either nil skips the status-code check.
	OldResponses, NewResponses map[string][]parser.DeclaredResponse
	// OldServer and NewServer are the contents' default backend URIs, and
	// BackendURI is the spec's.
	OldServer, NewServer, BackendURI string
}

// Input sources a reference can use.
const (
	SourcePath   = "path"
	SourceQuery  = "query"
	SourceHeader = "header"
	SourceBody   = "body"
)

// Warnings lists what the plan may break, in plan order, then the
// spec-wide warnings. Removed operations get none: their configuration is
// orphaned or deleted as a whole.
func (p *Plan) Warnings(in WarningInput) []Warning {
	out := []Warning{}
	for _, e := range p.Operations {
		if e.Old == nil || e.New == nil {
			continue
		}
		cfg := in.Config(e.Old.ID)
		op := strings.ToUpper(e.New.Method) + " " + e.New.Path
		add := func(w Warning) {
			w.Operation, w.NewID = op, e.New.ID
			out = append(out, w)
		}

		// Path parameters: renamed ones can be rewritten, others are gone.
		oldParams, newParams := pathParams(e.Old.Path), pathParams(e.New.Path)
		for _, name := range oldParams {
			if slices.Contains(newParams, name) {
				continue
			}
			refs := FindRefs(cfg, in.Spec, SourcePath, name)
			if len(refs) == 0 {
				continue
			}
			if to, ok := e.ParamRenames[name]; ok {
				add(Warning{Kind: WarnStaleParamRef, Source: SourcePath, Param: name, RenamedTo: to, Refs: refs,
					Message: fmt.Sprintf("%s path param %q, now %q. Rewriting path params updates them on this operation; spec-level items are shared and are not rewritten. Templates are matched as text, so some may be false positives.", uses(len(refs), true), name, to)})
				continue
			}
			add(Warning{Kind: WarnRemovedInput, Source: SourcePath, Param: name, Refs: refs,
				Message: fmt.Sprintf("%s path param %q, which the new path no longer has. Templates are matched as text, so some may be false positives.", uses(len(refs), false), name)})
		}

		// Query, header and body inputs the old operation declared.
		if e.oldOp != nil && e.newOp != nil {
			for _, s := range []struct {
				source   string
				old, new []string
			}{
				{SourceQuery, e.oldOp.DeclaredQueryParams, e.newOp.DeclaredQueryParams},
				{SourceHeader, e.oldOp.DeclaredHeaderParams, e.newOp.DeclaredHeaderParams},
				{SourceBody, e.oldOp.DeclaredBodyFields, e.newOp.DeclaredBodyFields},
			} {
				for _, name := range removedInputs(s.source, s.old, s.new) {
					refs := FindRefs(cfg, in.Spec, s.source, name)
					if len(refs) == 0 {
						continue
					}
					add(Warning{Kind: WarnRemovedInput, Source: s.source, Param: name, Refs: refs,
						Message: fmt.Sprintf("%s %s %q, which the operation no longer declares.", uses(len(refs), false), inputNoun(s.source), name)})
				}
			}
		}

		// Recorded responses on an operation whose method or path changed.
		if e.Old.Path != e.New.Path || !strings.EqualFold(e.Old.Method, e.New.Method) {
			var refs []ConfigRef
			for _, r := range cfg.Responses {
				if r.Recorded {
					refs = append(refs, ConfigRef{Type: RefRecordedResponse, ID: r.ID, Name: r.Name})
				}
			}
			if len(refs) > 0 {
				add(Warning{Kind: WarnRecordedPathChanged, Refs: refs,
					Message: fmt.Sprintf("%s recorded for %s %s. Their request signature includes the path, so they may stop matching.", wereRecorded(len(refs)), strings.ToUpper(e.Old.Method), e.Old.Path)})
			}
		}

		// Collection responses that lose their spec template.
		if e.oldOp != nil && in.OldResponses != nil && in.NewResponses != nil {
			olds := in.OldResponses[strings.ToUpper(e.oldOp.Method)+" "+e.oldOp.Path]
			news := in.NewResponses[op]
			for _, r := range cfg.Responses {
				if r.EffectiveKind() != models.ResponseKindCollection {
					continue
				}
				ref := ""
				if r.CollectionResponse != nil {
					ref = r.CollectionResponse.TemplateRef
				}
				if !declares(olds, r.StatusCode, ref) || declares(news, r.StatusCode, ref) {
					continue
				}
				what := fmt.Sprintf("status %d", r.StatusCode)
				if ref != "" {
					what += fmt.Sprintf(" with example %q", ref)
				}
				add(Warning{Kind: WarnStatusCodeRemoved, Refs: []ConfigRef{{Type: RefCollectionResponse, ID: r.ID, Name: r.Name}},
					Message: fmt.Sprintf("Collection response %q renders %s, which the operation no longer declares. It will render its data without a spec template.", r.Name, what)})
			}
		}
	}

	if in.OldServer != in.NewServer {
		msg := fmt.Sprintf("The spec's server URL changed from %q to %q.", in.OldServer, in.NewServer)
		switch in.BackendURI {
		case in.NewServer:
		case "":
			out = append(out, Warning{Kind: WarnServerURLChanged, Message: msg + " The backend URI is empty and stays empty."})
		default:
			out = append(out, Warning{Kind: WarnServerURLChanged, Message: msg + fmt.Sprintf(" Backend URI kept as %q.", in.BackendURI)})
		}
	}
	return out
}

// FindRefs lists the configuration in cfg and spec that reads the input key
// from source (path, query, header or body). Header names match without
// case; a body field also matches the fields under it. For path parameters
// it also matches response bodies and headers, condition values and
// validation outcomes as text (see TemplateRefs).
func FindRefs(cfg Config, spec SpecConfig, source, key string) []ConfigRef {
	match := keyMatcher(source, key)
	var tmpl *regexp.Regexp
	if source == SourcePath {
		tmpl = pathTemplateRE([]string{key})
	}
	var out []ConfigRef
	seen := map[ConfigRef]bool{}
	add := func(r ConfigRef) {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}

	for _, r := range cfg.Responses {
		if conditionsUse(r.Conditions, r.ConditionTree, source, match, tmpl) {
			add(ConfigRef{Type: RefResponseCondition, ID: r.ID, Name: r.Name})
		}
		if tmpl != nil && templatesUse(tmpl, r.Body, r.Headers) {
			add(ConfigRef{Type: RefResponseTemplate, ID: r.ID, Name: r.Name})
		}
		if collectionResponseUses(r.CollectionResponse, source, match) {
			add(ConfigRef{Type: RefCollectionResponse, ID: r.ID, Name: r.Name})
		}
	}
	for _, m := range cfg.Mappings {
		if mappingUses(m, source, match) {
			add(ConfigRef{Type: RefCollectionMapping, ID: m.ID, Name: m.Name, ResponseID: m.ResponseConfigID})
		}
	}
	for _, v := range cfg.Validations {
		if validationUses(v, source, match, tmpl) {
			add(ConfigRef{Type: RefValidationRule, ID: v.ID, Name: v.Name})
		}
	}
	if s := cfg.Settings; s != nil && signatureUses(s.SignatureConfig, source, match) {
		add(ConfigRef{Type: RefSignatureConfig, ID: s.ID})
	}
	for _, b := range cfg.StateBindings {
		if stateBindingUses(b, source, match, tmpl) {
			add(ConfigRef{Type: RefStateBinding, ID: b.ID, Name: b.Name, ResponseID: b.ResponseConfigID})
		}
	}
	for _, b := range spec.StateBindings {
		if stateBindingUses(b, source, match, tmpl) {
			add(ConfigRef{Type: RefStateBinding, ID: b.ID, Name: b.Name, Spec: true})
		}
	}

	for _, m := range spec.Mappings {
		if mappingUses(m, source, match) {
			add(ConfigRef{Type: RefCollectionMapping, ID: m.ID, Name: m.Name, Spec: true})
		}
	}
	for _, v := range spec.Validations {
		if validationUses(v, source, match, tmpl) {
			add(ConfigRef{Type: RefValidationRule, ID: v.ID, Name: v.Name, Spec: true})
		}
	}
	for _, mode := range []struct {
		name string
		cfg  models.ConditionalModeConfig
	}{{"ai", spec.ModePolicy.AI}, {"proxy", spec.ModePolicy.Proxy}} {
		if conditionsUse(mode.cfg.Conditions, mode.cfg.ConditionTree, source, match, tmpl) {
			add(ConfigRef{Type: RefModePolicy, ID: mode.name, Spec: true})
		}
	}
	return out
}

// RewritePathParams renames path parameter references in cfg, changing its
// records in place, and returns the records it changed. renames maps old
// names to new ones; all are renamed at once, so {a}/{b} to {b}/{a} works.
// Response bodies, headers, condition values and validation outcomes are
// rewritten as text. Script source is never changed.
func RewritePathParams(cfg Config, renames map[string]string) []models.Entity {
	if len(renames) == 0 {
		return nil
	}
	names := make([]string, 0, len(renames))
	for k := range renames {
		names = append(names, k)
	}
	re := pathTemplateRE(names)
	text := func(s string) (string, bool) {
		out := re.ReplaceAllStringFunc(s, func(m string) string {
			sub := re.FindStringSubmatch(m)
			// Groups: 1 dot prefix, 2 dot name; 3 call prefix, 4 open quote, 5 call name, 6 close quote.
			if sub[2] != "" {
				return sub[1] + renames[sub[2]]
			}
			return sub[3] + sub[4] + renames[sub[5]] + sub[6]
		})
		return out, out != s
	}
	key := func(source, k string) (string, bool) {
		if source != SourcePath {
			return k, false
		}
		if to, ok := renames[k]; ok {
			return to, true
		}
		return k, false
	}

	var changed []models.Entity
	for _, r := range cfg.Responses {
		c := rewriteConditions(r.Conditions, r.ConditionTree, key, text)
		if b, ok := text(r.Body); ok {
			r.Body, c = b, true
		}
		for h, v := range r.Headers {
			if nv, ok := text(v); ok {
				r.Headers[h], c = nv, true
			}
		}
		if cr := r.CollectionResponse; cr != nil {
			c = rewriteCollectionResponse(cr, key) || c
		}
		if c {
			changed = append(changed, r)
		}
	}
	for _, m := range cfg.Mappings {
		c := false
		for _, rules := range [][]models.FieldMappingRule{m.FilterRules, m.DataRules} {
			for i := range rules {
				if k, ok := key(rules[i].SourceType, rules[i].SourceKey); ok {
					rules[i].SourceKey, c = k, true
				}
			}
		}
		if c {
			changed = append(changed, m)
		}
	}
	for _, v := range cfg.Validations {
		c := rewriteConditions(nil, v.ConditionTree, key, text)
		for _, props := range []map[string]string{v.OnSuccess, v.OnFailure} {
			for k, val := range props {
				if nv, ok := text(val); ok {
					props[k], c = nv, true
				}
			}
		}
		if c {
			changed = append(changed, v)
		}
	}
	for _, b := range cfg.StateBindings {
		c := rewriteConditions(nil, b.When, key, text)
		for _, r := range stateBindingRules(b) {
			if k, ok := key(r.SourceType, r.SourceKey); ok {
				r.SourceKey, c = k, true
			}
		}
		if c {
			changed = append(changed, b)
		}
	}
	if s := cfg.Settings; s != nil && s.SignatureConfig != nil {
		c := false
		for i, p := range s.SignatureConfig.PathParams {
			if to, ok := renames[p]; ok {
				s.SignatureConfig.PathParams[i], c = to, true
			}
		}
		if c {
			changed = append(changed, s)
		}
	}
	return changed
}

// TemplateRefs reports whether text reads one of the path parameters names
// the ways templates can: .Path.name, path "name", index .Path "name" and
// the legacy path.name. It is a text match.
func TemplateRefs(text string, names ...string) bool {
	return len(names) > 0 && pathTemplateRE(names).MatchString(text)
}

// pathTemplateRE matches template reads of the path parameters names.
// Groups: 1 dot prefix, 2 name; or 3 call prefix, 4 quote, 5 name, 6 quote.
func pathTemplateRE(names []string) *regexp.Regexp {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = regexp.QuoteMeta(n)
	}
	// Longest first, so a name that prefixes another does not win.
	sort.Slice(quoted, func(i, j int) bool { return len(quoted[i]) > len(quoted[j]) })
	alt := strings.Join(quoted, "|")
	return regexp.MustCompile(`(\.Path\.|\bpath\.)(` + alt + `)\b|(\bpath\s+|\bindex\s+\.Path\s+)(["` + "`" + `])(` + alt + `)(["` + "`" + `])`)
}

// keyMatcher returns whether a reference key names the input key of source.
func keyMatcher(source, key string) func(string) bool {
	switch source {
	case SourceHeader:
		return func(k string) bool { return strings.EqualFold(k, key) }
	case SourceBody:
		return func(k string) bool {
			k = strings.TrimPrefix(strings.TrimPrefix(k, "$"), ".")
			return k == key || strings.HasPrefix(k, key+".")
		}
	default:
		return func(k string) bool { return k == key }
	}
}

func conditionsUse(conds []models.Condition, tree *models.ConditionNode, source string, match func(string) bool, tmpl *regexp.Regexp) bool {
	use := func(c *models.Condition) bool {
		return (c.Source == source && match(c.Key)) || (tmpl != nil && tmpl.MatchString(c.Value))
	}
	for i := range conds {
		if use(&conds[i]) {
			return true
		}
	}
	return treeAny(tree, use)
}

func treeAny(n *models.ConditionNode, fn func(*models.Condition) bool) bool {
	if n == nil {
		return false
	}
	if n.Condition != nil && fn(n.Condition) {
		return true
	}
	for _, c := range n.Children {
		if treeAny(c, fn) {
			return true
		}
	}
	return false
}

func templatesUse(re *regexp.Regexp, body string, headers map[string]string) bool {
	if re.MatchString(body) {
		return true
	}
	for _, v := range headers {
		if re.MatchString(v) {
			return true
		}
	}
	return false
}

// bindings calls fn for every value binding of a collection response.
func bindings(cr *models.CollectionResponseConfig, fn func(*models.ValueBinding)) {
	if cr == nil {
		return
	}
	filters := func(fs []models.CollectionFilter) {
		for i := range fs {
			fn(&fs[i].Value)
		}
	}
	filters(cr.Primary.FilterRules)
	filters(cr.Primary.DataRules)
	for i := range cr.AdditionalMappers {
		filters(cr.AdditionalMappers[i].FilterRules)
		filters(cr.AdditionalMappers[i].DataRules)
	}
	for i := range cr.Overrides {
		fn(&cr.Overrides[i].Value)
	}
}

func collectionResponseUses(cr *models.CollectionResponseConfig, source string, match func(string) bool) bool {
	found := false
	bindings(cr, func(b *models.ValueBinding) {
		if string(b.Source) == source && match(b.Key) {
			found = true
		}
	})
	return found
}

func rewriteCollectionResponse(cr *models.CollectionResponseConfig, key func(source, k string) (string, bool)) bool {
	changed := false
	bindings(cr, func(b *models.ValueBinding) {
		if k, ok := key(string(b.Source), b.Key); ok {
			b.Key, changed = k, true
		}
	})
	return changed
}

func mappingUses(m *models.CollectionMapping, source string, match func(string) bool) bool {
	for _, rules := range [][]models.FieldMappingRule{m.FilterRules, m.DataRules} {
		for _, r := range rules {
			if r.SourceType == source && match(r.SourceKey) {
				return true
			}
		}
	}
	return false
}

// stateBindingRules returns pointers to every value rule of a binding.
func stateBindingRules(b *models.StateMachineBinding) []*models.FieldMappingRule {
	out := []*models.FieldMappingRule{&b.InstanceKey}
	if b.Event != nil {
		out = append(out, b.Event)
	}
	if b.IdempotencyKey != nil {
		out = append(out, b.IdempotencyKey)
	}
	for i := range b.Attributes {
		out = append(out, &b.Attributes[i])
	}
	return out
}

func stateBindingUses(b *models.StateMachineBinding, source string, match func(string) bool, tmpl *regexp.Regexp) bool {
	for _, r := range stateBindingRules(b) {
		if r.SourceType == source && match(r.SourceKey) {
			return true
		}
	}
	return conditionsUse(nil, b.When, source, match, tmpl)
}

func validationUses(v *models.ValidationRule, source string, match func(string) bool, tmpl *regexp.Regexp) bool {
	if conditionsUse(nil, v.ConditionTree, source, match, tmpl) {
		return true
	}
	if tmpl == nil {
		return false
	}
	for _, props := range []map[string]string{v.OnSuccess, v.OnFailure} {
		for _, val := range props {
			if tmpl.MatchString(val) {
				return true
			}
		}
	}
	return false
}

func signatureUses(s *models.SignatureConfig, source string, match func(string) bool) bool {
	if s == nil {
		return false
	}
	var names []string
	switch source {
	case SourcePath:
		names = s.PathParams
	case SourceQuery:
		names = s.QueryParams
	case SourceHeader:
		if s.HeadersConfigured {
			names = s.Headers
		}
	}
	return slices.ContainsFunc(names, match)
}

func rewriteConditions(conds []models.Condition, tree *models.ConditionNode, key func(source, k string) (string, bool), text func(string) (string, bool)) bool {
	changed := false
	fix := func(c *models.Condition) bool {
		if k, ok := key(c.Source, c.Key); ok {
			c.Key, changed = k, true
		}
		if v, ok := text(c.Value); ok {
			c.Value, changed = v, true
		}
		return false
	}
	for i := range conds {
		fix(&conds[i])
	}
	treeAll(tree, fix)
	return changed
}

func treeAll(n *models.ConditionNode, fn func(*models.Condition) bool) {
	if n == nil {
		return
	}
	if n.Condition != nil {
		fn(n.Condition)
	}
	for _, c := range n.Children {
		treeAll(c, fn)
	}
}

// pathParams lists the {names} in a path pattern.
func pathParams(path string) []string {
	var out []string
	for _, seg := range strings.Split(path, "/") {
		if isParam(seg) {
			out = append(out, strings.Trim(seg, "{}"))
		}
	}
	return out
}

// removedInputs lists the inputs in old that are not in next. A body field
// whose parent is also removed is left out: the parent's warning covers it.
func removedInputs(source string, old, next []string) []string {
	match := func(list []string, name string) bool {
		if source == SourceHeader {
			return slices.ContainsFunc(list, func(s string) bool { return strings.EqualFold(s, name) })
		}
		return slices.Contains(list, name)
	}
	var gone []string
	for _, name := range old {
		if !match(next, name) {
			gone = append(gone, name)
		}
	}
	sort.Strings(gone)
	if source != SourceBody {
		return gone
	}
	var out []string
	for _, name := range gone {
		covered := slices.ContainsFunc(out, func(p string) bool { return strings.HasPrefix(name, p+".") })
		if !covered {
			out = append(out, name)
		}
	}
	return out
}

func declares(list []parser.DeclaredResponse, status int, example string) bool {
	return slices.ContainsFunc(list, func(d parser.DeclaredResponse) bool {
		return d.StatusCode == status && (example == "" || d.ExampleName == example)
	})
}

func inputNoun(source string) string {
	switch source {
	case SourceQuery:
		return "query param"
	case SourceHeader:
		return "header"
	case SourceBody:
		return "body field"
	}
	return "path param"
}

// uses is the subject of a reference warning: "1 item uses", "2 items still use".
func uses(n int, still bool) string {
	verb := "use"
	if n == 1 {
		verb = "uses"
	}
	if still {
		verb = "still " + verb
	}
	return plural(n, "item") + " " + verb
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func wereRecorded(n int) string {
	if n == 1 {
		return "1 recorded response was"
	}
	return fmt.Sprintf("%d recorded responses were", n)
}
