package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// reimportOptions are the flags of the reimport command.
type reimportOptions struct {
	server            string
	spec              string
	file              string
	undo              bool
	yes               bool
	dryRun            bool
	allowRemovals     bool
	removedPolicy     string
	rewritePathParams bool
	// rewritePathParamsSet is whether --rewrite-path-params was given.
	rewritePathParamsSet bool
	keepInfo             bool
	insecure             bool
}

var reimportOpts reimportOptions

var reimportCmd = &cobra.Command{
	Use:   "reimport",
	Short: "Update a spec on a running server from new OpenAPI content",
	Long: `Replaces a spec's OpenAPI content on a running go-virtual server through its
admin API, keeping the configuration of operations that stay or are renamed.

It shows the plan first. On a terminal it asks before applying; elsewhere
(CI) it applies only with --yes. A plan that removes operations, or that has
operations it could not match unambiguously, is refused without
--allow-removals, so a wrong file cannot quietly orphan or delete
configuration.

  go-virtual reimport --spec pets --file openapi.yaml
  go-virtual reimport --spec pets --file openapi.yaml --yes --allow-removals
  go-virtual reimport --spec pets --undo            # back to the previous content
                                                    # (rewrites renamed path params too)

--spec takes a spec ID or its exact name. --file - reads standard input.`,
	Args: cobra.NoArgs,
	// A refused plan is not a usage mistake, and main prints the error.
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		o := reimportOpts
		o.rewritePathParamsSet = cmd.Flags().Changed("rewrite-path-params")
		if o.server == "" {
			o.server = defaultServerURL()
		}
		client := &http.Client{Timeout: 60 * time.Second}
		if o.insecure {
			client.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
		}
		r := &reimporter{
			opts:   o,
			client: client,
			out:    cmd.OutOrStdout(),
			prompt: newPrompter(o.yes),
			stdin:  os.Stdin,
		}
		return r.run()
	},
}

func init() {
	f := reimportCmd.Flags()
	f.StringVar(&reimportOpts.server, "server", "", "server URL (default: this config's server on 127.0.0.1)")
	f.StringVar(&reimportOpts.spec, "spec", "", "spec ID or exact name (required)")
	f.StringVarP(&reimportOpts.file, "file", "f", "", "new OpenAPI content, YAML or JSON; - for standard input")
	f.BoolVar(&reimportOpts.undo, "undo", false, "re-import the content the last update replaced")
	f.BoolVarP(&reimportOpts.yes, "yes", "y", false, "apply without asking")
	f.BoolVar(&reimportOpts.dryRun, "dry-run", false, "show the plan and change nothing")
	f.BoolVar(&reimportOpts.allowRemovals, "allow-removals", false, "apply a plan that removes operations or has ambiguous matches")
	f.StringVar(&reimportOpts.removedPolicy, "removed-policy", "orphan", `what happens to removed operations' configuration: "orphan" or "delete"`)
	f.BoolVar(&reimportOpts.rewritePathParams, "rewrite-path-params", false, "rename references to renamed path parameters (on by default with --undo)")
	f.BoolVar(&reimportOpts.keepInfo, "keep-info", false, "keep the spec's name, description and version")
	f.BoolVar(&reimportOpts.insecure, "insecure", false, "skip TLS certificate verification")
	rootCmd.AddCommand(reimportCmd)
}

// defaultServerURL is the server this configuration runs, on loopback.
func defaultServerURL() string {
	port := viper.GetInt("server.port")
	if port <= 0 {
		port = 8080
	}
	host := viper.GetString("server.host")
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	scheme := "http"
	if viper.GetBool("server.tls.enabled") {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s:%d", scheme, host, port)
}

// reimporter runs the reimport command against the admin API.
type reimporter struct {
	opts   reimportOptions
	client *http.Client
	out    io.Writer
	prompt *prompter
	stdin  io.Reader
}

// The parts of the API's answers the command reads.
type (
	cliRef struct {
		Method string `json:"method"`
		Path   string `json:"path"`
	}
	cliEntry struct {
		Kind         string            `json:"kind"`
		How          string            `json:"how"`
		Old          *cliRef           `json:"old"`
		New          *cliRef           `json:"new"`
		Changes      []string          `json:"changes"`
		ParamRenames map[string]string `json:"paramRenames"`
		Attached     *struct {
			Responses int `json:"responses"`
		} `json:"attached"`
	}
	cliSummary struct {
		Unchanged, Modified, Renamed, Restored, Added, Removed, Ambiguous int
	}
	cliWarning struct {
		Operation string `json:"operation"`
		Kind      string `json:"kind"`
		Message   string `json:"message"`
	}
	cliPreview struct {
		Rev      int64      `json:"rev"`
		PlanHash string     `json:"planHash"`
		Summary  cliSummary `json:"summary"`
		Info     struct {
			OldVersion string `json:"oldVersion"`
			NewVersion string `json:"newVersion"`
		} `json:"info"`
		Operations []cliEntry `json:"operations"`
		Ambiguous  []struct {
			Old []cliRef `json:"old"`
			New []cliRef `json:"new"`
		} `json:"ambiguous"`
		Warnings []cliWarning `json:"warnings"`
	}
	cliSpec struct {
		ID              string `json:"id"`
		Name            string `json:"name"`
		Content         string `json:"content"`
		PreviousContent string `json:"previousContent"`
	}
)

// apiError is a non-2xx answer from the admin API.
type apiError struct {
	status int
	msg    string
	kind   string
}

func (e *apiError) Error() string { return fmt.Sprintf("server answered %d: %s", e.status, e.msg) }

func (r *reimporter) run() error {
	o := r.opts
	if o.spec == "" {
		return errors.New("--spec is required")
	}
	if (o.file == "") == !o.undo {
		return errors.New("give exactly one of --file and --undo")
	}
	if o.file == "-" && !o.yes && !o.dryRun {
		return errors.New("--file - reads the content from standard input, so it cannot ask there too: add --yes or --dry-run")
	}
	// Undo puts things back, so references follow renamed path params back
	// too, unless asked otherwise.
	if o.undo && !o.rewritePathParamsSet {
		o.rewritePathParams = true
	}
	if o.removedPolicy != "orphan" && o.removedPolicy != "delete" {
		return errors.New(`--removed-policy must be "orphan" or "delete"`)
	}

	spec, err := r.findSpec(o.spec)
	if err != nil {
		return err
	}
	var content string
	switch {
	case o.undo:
		if spec.PreviousContent == "" {
			return fmt.Errorf("spec %q has no previous content to go back to", spec.Name)
		}
		content = spec.PreviousContent
	case o.file == "-":
		data, err := io.ReadAll(r.stdin)
		if err != nil {
			return fmt.Errorf("read standard input: %w", err)
		}
		content = string(data)
	default:
		data, err := os.ReadFile(o.file)
		if err != nil {
			return err
		}
		content = string(data)
	}
	if strings.TrimSpace(content) == "" {
		return errors.New("the new content is empty")
	}

	var p cliPreview
	if err := r.call("POST", "/specs/"+url.PathEscape(spec.ID)+"/reimport/preview", map[string]any{"content": content}, &p); err != nil {
		return err
	}
	r.printPlan(spec, &p)

	if !planChanges(&p) {
		r.println("No changes.")
		return nil
	}
	if o.dryRun {
		r.println("Dry run: nothing applied.")
		return nil
	}
	risky := p.Summary.Removed > 0 || p.Summary.Ambiguous > 0
	if risky && !o.allowRemovals {
		if !r.prompt.interactive {
			return fmt.Errorf("the plan removes %d operation(s) and has %d ambiguous group(s); check them and rerun with --allow-removals", p.Summary.Removed, p.Summary.Ambiguous)
		}
		if !r.prompt.PromptBool("The plan removes operations or leaves some unmatched. Continue?", false) {
			return errors.New("not applied")
		}
	}
	if !o.yes {
		if !r.prompt.interactive {
			return errors.New("not a terminal: pass --yes to apply")
		}
		if !r.prompt.PromptBool("Apply these changes?", false) {
			return errors.New("not applied")
		}
	}

	body := map[string]any{
		"content":           content,
		"rev":               p.Rev,
		"planHash":          p.PlanHash,
		"removedPolicy":     o.removedPolicy,
		"updateInfo":        !o.keepInfo,
		"rewritePathParams": o.rewritePathParams,
	}
	var applied struct {
		Summary   cliSummary `json:"summary"`
		Rewritten int        `json:"rewritten"`
		Rev       int64      `json:"rev"`
	}
	if err := r.call("POST", "/specs/"+url.PathEscape(spec.ID)+"/reimport", body, &applied); err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.status == http.StatusConflict {
			return fmt.Errorf("the spec or its configuration changed since the preview; nothing was applied, run the command again (%s)", ae.msg)
		}
		return err
	}
	s := applied.Summary
	r.printf("Applied: %d renamed, %d modified, %d added, %d removed, %d restored. Spec is at rev %d.\n",
		s.Renamed, s.Modified, s.Added, s.Removed, s.Restored, applied.Rev)
	if applied.Rewritten > 0 {
		r.printf("Path parameter references updated in %d item(s).\n", applied.Rewritten)
	}
	return nil
}

// findSpec finds a spec by ID, or else by exact name.
func (r *reimporter) findSpec(key string) (*cliSpec, error) {
	var spec cliSpec
	err := r.call("GET", "/specs/"+url.PathEscape(key), nil, &spec)
	if err == nil {
		return &spec, nil
	}
	var ae *apiError
	if !errors.As(err, &ae) || ae.status != http.StatusNotFound {
		return nil, err
	}
	var list []cliSpec
	if err := r.call("GET", "/specs", nil, &list); err != nil {
		return nil, err
	}
	var found []cliSpec
	for _, s := range list {
		if s.Name == key {
			found = append(found, s)
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("no spec has the ID or name %q", key)
	case 1:
		// The list leaves the content out; read the spec itself.
		if err := r.call("GET", "/specs/"+url.PathEscape(found[0].ID), nil, &spec); err != nil {
			return nil, err
		}
		return &spec, nil
	default:
		return nil, fmt.Errorf("%d specs are named %q; pass the spec ID", len(found), key)
	}
}

// call sends a JSON request to the admin API and decodes the answer into out.
func (r *reimporter) call(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, strings.TrimRight(r.opts.server, "/")+"/_api"+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach the server at %s: %w", r.opts.server, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
			Kind  string `json:"kind"`
		}
		msg := strings.TrimSpace(string(data))
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			msg = e.Error
		}
		return &apiError{status: resp.StatusCode, msg: msg, kind: e.Kind}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("unexpected answer from %s %s: %w", method, path, err)
	}
	return nil
}

func planChanges(p *cliPreview) bool {
	s := p.Summary
	return s.Modified+s.Renamed+s.Restored+s.Added+s.Removed > 0 || p.Info.OldVersion != p.Info.NewVersion
}

// printPlan writes the plan the way a reviewer reads it: what moves, what
// goes, what is new, then the warnings.
func (r *reimporter) printPlan(spec *cliSpec, p *cliPreview) {
	s := p.Summary
	r.printf("Spec %q (%s)", spec.Name, spec.ID)
	if p.Info.OldVersion != p.Info.NewVersion {
		r.printf(", version %s -> %s", orDash(p.Info.OldVersion), orDash(p.Info.NewVersion))
	}
	r.printf("\n  %d unchanged, %d modified, %d renamed, %d restored, %d added, %d removed",
		s.Unchanged, s.Modified, s.Renamed, s.Restored, s.Added, s.Removed)
	if s.Ambiguous > 0 {
		r.printf(", %d ambiguous", s.Ambiguous)
	}
	r.println()

	order := map[string]int{"renamed": 0, "restored": 1, "modified": 2, "removed": 3, "added": 4}
	entries := make([]cliEntry, 0, len(p.Operations))
	for _, e := range p.Operations {
		if _, ok := order[e.Kind]; ok {
			entries = append(entries, e)
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return order[entries[i].Kind] < order[entries[j].Kind] })
	for _, e := range entries {
		line := fmt.Sprintf("  %-9s ", e.Kind)
		switch {
		case e.Old != nil && e.New != nil && (e.Old.Method != e.New.Method || e.Old.Path != e.New.Path):
			line += label(e.Old) + " -> " + label(e.New)
		case e.New != nil:
			line += label(e.New)
		default:
			line += label(e.Old)
		}
		var notes []string
		if e.How != "" && e.How != "exact" {
			notes = append(notes, e.How)
		}
		if e.Kind == "modified" && len(e.Changes) > 0 {
			notes = append(notes, "changed: "+strings.Join(e.Changes, ", "))
		}
		if e.Attached != nil && e.Attached.Responses > 0 {
			notes = append(notes, fmt.Sprintf("%d response(s)", e.Attached.Responses))
		}
		if len(notes) > 0 {
			line += "  (" + strings.Join(notes, "; ") + ")"
		}
		r.println(line)
	}
	for _, g := range p.Ambiguous {
		olds, news := make([]string, len(g.Old)), make([]string, len(g.New))
		for i := range g.Old {
			olds[i] = label(&g.Old[i])
		}
		for i := range g.New {
			news[i] = label(&g.New[i])
		}
		r.printf("  ambiguous %s <-> %s (applied as removed and added)\n", strings.Join(olds, ", "), strings.Join(news, ", "))
	}
	for _, wn := range p.Warnings {
		prefix := "  warning: "
		if wn.Operation != "" {
			prefix += wn.Operation + ": "
		}
		r.println(prefix + wn.Message)
	}
}

// printf and println write to the command's output; a failed write to a
// terminal or pipe has nowhere better to be reported.
func (r *reimporter) printf(format string, args ...any) { _, _ = fmt.Fprintf(r.out, format, args...) }
func (r *reimporter) println(args ...any)               { _, _ = fmt.Fprintln(r.out, args...) }

func label(r *cliRef) string {
	if r == nil {
		return ""
	}
	return strings.ToUpper(r.Method) + " " + r.Path
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
