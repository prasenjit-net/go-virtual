package admin

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// Warnings never block a write. They point at configuration that is
// stored but will probably not do what was meant, in one sentence that
// names the record and the fix.

// templateRef matches .Script.key, .Collection.key, .State.key and
// .Validation.name in a template.
var templateRef = regexp.MustCompile(`\.(Script|Collection|State|Validation)\.([A-Za-z_][A-Za-z0-9_]*)`)

// outputKeys lists the output keys and validation rule names that the
// steps of scopes give, by source.
type outputKeys map[string]map[string]bool

func (k outputKeys) add(source, key string) {
	if k[source] == nil {
		k[source] = map[string]bool{}
	}
	k[source][key] = true
}

func (k outputKeys) has(source, key string) bool { return k[source][key] }

func (k outputKeys) list(source string) string {
	var keys []string
	for key := range k[source] {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return "none"
	}
	return strings.Join(keys, ", ")
}

func collectKeys(view catalog.Reader, scopes ...models.Scope) outputKeys {
	keys := outputKeys{}
	for _, scope := range scopes {
		for _, step := range PipelineSteps(view, scope) {
			switch {
			case step.Script != nil:
				keys.add(models.SourceScriptOutput, step.Script.OutputKey)
			case step.Validation != nil:
				keys.add(models.SourceValidation, step.Validation.Name)
			case step.Collection != nil:
				keys.add(models.SourceCollectionOutput, step.Collection.OutputKey)
			case step.State != nil:
				keys.add(models.SourceState, step.State.OutputKey)
			}
		}
	}
	return keys
}

var sourceNoun = map[string]string{
	models.SourceScriptOutput:     "script binding with outputKey",
	models.SourceValidation:       "validation rule named",
	models.SourceCollectionOutput: "collection mapping with outputKey",
	models.SourceState:            "state machine binding with outputKey",
}

var templateSource = map[string]string{
	"Script":     models.SourceScriptOutput,
	"Validation": models.SourceValidation,
	"Collection": models.SourceCollectionOutput,
	"State":      models.SourceState,
}

// ResponseWarnings checks response config cfg against the snapshot view.
func (s *Service) ResponseWarnings(view catalog.Reader, cfg *models.ResponseConfig) []string {
	var out []string
	name := fmt.Sprintf("response %q (%s)", cfg.Name, cfg.ID)

	if err := s.tmpl.ValidateBodyTemplate(cfg.Body); err != nil {
		out = append(out, fmt.Sprintf("%s: the body template does not parse (%v); it will be sent with only {{var}} placeholders replaced. See get_guide templating.", name, err))
	}
	for header, value := range cfg.Headers {
		if err := s.tmpl.ValidateBodyTemplate(value); err != nil {
			out = append(out, fmt.Sprintf("%s: the %s header template does not parse (%v).", name, header, err))
		}
	}
	if !cfg.Enabled {
		out = append(out, name+" is disabled and is never matched. Set enabled: true to use it.")
	}

	if err := ValidateConditions(allConditions(cfg)); err != nil {
		out = append(out, fmt.Sprintf("%s: %v; the condition will not match as meant. See get_guide conditions.", name, err))
	}

	op, ok := view.Operation(cfg.OperationID)
	if !ok {
		return out
	}
	// Conditions are evaluated before the response's own pipeline runs, so
	// they can only see spec and operation steps. Templates render after
	// it, so they also see the response's steps.
	condKeys := collectKeys(view, models.SpecScope(op.SpecID), models.OperationScope(op.ID))
	tmplKeys := collectKeys(view, models.SpecScope(op.SpecID), models.OperationScope(op.ID), models.ResponseScope(cfg.ID))

	for _, cond := range allConditions(cfg) {
		noun, ok := sourceNoun[cond.Source]
		if !ok {
			continue
		}
		key, _, _ := strings.Cut(cond.Key, ".")
		if key != "" && !condKeys.has(cond.Source, key) {
			out = append(out, fmt.Sprintf("%s: a condition reads %s %q, but no %s %q runs at spec or operation scope (have: %s). Response-scope steps run after matching, so conditions cannot see them.",
				name, cond.Source, cond.Key, noun, key, condKeys.list(cond.Source)))
		}
	}
	seen := map[string]bool{}
	texts := []string{cfg.Body}
	for _, v := range cfg.Headers {
		texts = append(texts, v)
	}
	for _, text := range texts {
		for _, m := range templateRef.FindAllStringSubmatch(text, -1) {
			source, key := templateSource[m[1]], m[2]
			if seen[source+"."+key] || tmplKeys.has(source, key) {
				continue
			}
			seen[source+"."+key] = true
			out = append(out, fmt.Sprintf("%s: the template reads .%s.%s, but no %s %q runs for this response (have: %s).",
				name, m[1], key, sourceNoun[source], key, tmplKeys.list(source)))
		}
	}

	if cfg.Enabled && len(allConditions(cfg)) == 0 {
		for _, other := range view.Responses(cfg.OperationID) {
			if other.ID != cfg.ID && other.Enabled && other.Priority == cfg.Priority && len(allConditions(other)) == 0 {
				out = append(out, fmt.Sprintf("%s and response %q (%s) both have priority %d and no conditions: only one of them can ever match. Give one a condition or a different priority.",
					name, other.Name, other.ID, cfg.Priority))
			}
		}
	}
	return out
}

// SpecWarnings checks spec id against the snapshot view.
func (s *Service) SpecWarnings(view catalog.Reader, spec *models.Spec) []string {
	var out []string
	name := fmt.Sprintf("spec %q (%s)", spec.Name, spec.ID)
	if !spec.Enabled {
		out = append(out, name+" is disabled: none of its operations is served. Set enabled: true with configure_spec.")
	}
	if !spec.UseExampleFallback {
		var bare int
		for _, op := range view.Operations(spec.ID) {
			if len(view.Responses(op.ID)) == 0 {
				bare++
			}
		}
		if bare > 0 {
			out = append(out, fmt.Sprintf("%s: %d operation(s) have no response config and useExampleFallback is off, so they answer 404 \"No matching response configuration\". Add responses, or turn useExampleFallback on to serve the spec's examples.", name, bare))
		}
	}
	return out
}

// allConditions returns the conditions cfg is matched on: the leaves of
// its tree when it has one (the tree replaces the flat list), else the
// flat list.
func allConditions(cfg *models.ResponseConfig) []models.Condition {
	if cfg.ConditionTree == nil {
		return cfg.Conditions
	}
	var out []models.Condition
	var walk func(n *models.ConditionNode)
	walk = func(n *models.ConditionNode) {
		if n == nil {
			return
		}
		if n.Condition != nil {
			out = append(out, *n.Condition)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(cfg.ConditionTree)
	return out
}

// StepWarnings checks pipeline step id (any of the four types) of scope:
// that it runs, and that its output key is not also written by another
// step of the same scope, which would overwrite one with the other.
func StepWarnings(view catalog.Reader, scope models.Scope, id string) []string {
	warnings := []string{}
	steps := PipelineSteps(view, scope)
	var self *models.PipelineStep
	for i := range steps {
		if StepID(steps[i]) == id {
			self = &steps[i]
		}
	}
	if self == nil {
		return warnings
	}
	source, key, enabled := stepOutput(*self)
	if !enabled {
		warnings = append(warnings, fmt.Sprintf("%s step %s is disabled: it does not run.", self.Type, id))
	}
	for _, other := range steps {
		if StepID(other) == id {
			continue
		}
		if s, k, _ := stepOutput(other); s == source && k == key {
			warnings = append(warnings, fmt.Sprintf("%s step %s on this %s also writes %q: the later one replaces the other's output. Use a different outputKey (or rule name).", other.Type, StepID(other), scope.Kind(), key))
		}
	}
	return warnings
}

// stepOutput returns the condition source and key a step's output is read
// under, and whether the step is enabled.
func stepOutput(step models.PipelineStep) (source, key string, enabled bool) {
	switch {
	case step.Script != nil:
		return models.SourceScriptOutput, step.Script.OutputKey, step.Script.Enabled
	case step.Validation != nil:
		return models.SourceValidation, step.Validation.Name, step.Validation.Enabled
	case step.Collection != nil:
		return models.SourceCollectionOutput, step.Collection.OutputKey, step.Collection.Enabled
	case step.State != nil:
		return models.SourceState, step.State.OutputKey, step.State.Enabled
	}
	return "", "", false
}
