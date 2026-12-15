package mcp

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/prasenjit/go-virtual/internal/models"
)

// Tool input schemas are inferred from the Go input types, then adjusted:
// nested objects get no required fields (the admin layer validates them and
// says what is wrong in words), recursive and free-form model types get a
// hand-written schema, and closed sets become enums.

var conditionOperators = toAny(models.ValidOperators())

var conditionSources = toAny(models.ValidSources())

func toAny(list []string) []any {
	out := make([]any, len(list))
	for i, v := range list {
		out[i] = v
	}
	return out
}

// conditionSchema describes one condition.
func conditionSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type:        "object",
		Description: "One test on the request or on a pipeline step's output. See get_guide conditions.",
		Properties: map[string]*jsonschema.Schema{
			"source": {Type: "string", Enum: conditionSources, Description: "What to read: path, query, header, body (gjson path), script/collection/state (outputKey.field), validation (ruleName._status or ruleName.field), signature."},
			"key":    {Type: "string", Description: "Parameter or header name, gjson path into the body, or outputKey.field / ruleName.field for pipeline sources."},
			"operator": {Type: "string", Enum: conditionOperators,
				Description: "eq, contains, regex, exists, gt/lt/gte/lte (numbers), startsWith, endsWith, and date operators. Use negate for 'not'."},
			"value":  {Type: "string", Description: "Expected value. Not needed for exists, dateInPast, dateInFuture, dateToday."},
			"format": {Type: "string", Description: "Go time layout for date operators, e.g. 2006-01-02."},
			"negate": {Type: "boolean", Description: "Invert the result: eq+negate is 'not equal'."},
		},
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}

// conditionTreeSchema describes a condition tree without recursion: the
// admin layer checks the nested nodes.
func conditionTreeSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Types:       []string{"null", "object"},
		Description: `An AND/OR/NOT tree of conditions; replaces the flat conditions list when set. A node is either {"operator":"AND"|"OR"|"NOT","children":[node,...]} or {"condition":{...}}.`,
		Properties: map[string]*jsonschema.Schema{
			"operator":  {Type: "string", Enum: []any{"AND", "OR", "NOT"}},
			"children":  {Type: "array", Items: &jsonschema.Schema{Type: "object"}},
			"condition": conditionSchema(),
		},
	}
}

// typeSchemas replaces the inferred schema of model types that recurse or
// are better described by hand.
func typeSchemas() map[reflect.Type]*jsonschema.Schema {
	return map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[models.Condition]():     conditionSchema(),
		reflect.TypeFor[models.ConditionNode](): conditionTreeSchema(),
		reflect.TypeFor[models.CollectionResponseConfig](): {
			Types:       []string{"null", "object"},
			Description: `Only for kind "collection": the collection query and field mapping that build the body. Checked against the operation's response schema.`,
		},
	}
}

// inputSchema infers T's schema and adjusts it. enums maps a dotted path
// ("scope", "conditions.items.operator") to its allowed values.
func inputSchema[T any](enums map[string][]any) *jsonschema.Schema {
	s, err := jsonschema.For[T](&jsonschema.ForOptions{TypeSchemas: typeSchemas()})
	if err != nil {
		panic(fmt.Sprintf("mcp: input schema for %T: %v", *new(T), err))
	}
	for _, p := range s.Properties {
		dropRequired(p)
	}
	for path, values := range enums {
		target := at(s, path)
		if target == nil {
			panic("mcp: no schema property " + path)
		}
		target.Enum = values
	}
	return s
}

// dropRequired removes required lists below the top level.
func dropRequired(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	s.Required = nil
	for _, p := range s.Properties {
		dropRequired(p)
	}
	dropRequired(s.Items)
	dropRequired(s.AdditionalProperties)
}

func at(s *jsonschema.Schema, path string) *jsonschema.Schema {
	for _, part := range strings.Split(path, ".") {
		if s == nil {
			return nil
		}
		if part == "items" {
			s = s.Items
			continue
		}
		s = s.Properties[part]
	}
	return s
}
