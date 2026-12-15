package condition

import "github.com/prasenjit/go-virtual/internal/models"

// Doc describes a condition source or operator for the generated
// reference.
type Doc struct {
	Name  string `json:"name"`
	Key   string `json:"key,omitempty"`   // sources: what the key names
	Value string `json:"value,omitempty"` // operators: what the value holds
	Doc   string `json:"doc"`
}

// dateValue is what a date operator's value may be.
const dateValue = "a date in the format (or any common layout), or now, today, yesterday, tomorrow, now+7d, now-2h, now+30m"

var sourceDocs = map[string]Doc{
	models.SourcePath:             {Key: "path parameter name", Doc: "a path parameter"},
	models.SourceQuery:            {Key: "query parameter name", Doc: "the first value of a query parameter"},
	models.SourceHeader:           {Key: "header name (any case)", Doc: "a request header"},
	models.SourceBody:             {Key: "gjson path, e.g. user.email or items.0.id", Doc: "a value in the JSON request body"},
	models.SourceSignature:        {Key: "unused", Doc: "the request signature (hash of method, path, query, chosen headers and body), as recorded responses use"},
	models.SourceScriptOutput:     {Key: "<outputKey>.<field>", Doc: "a script binding's result"},
	models.SourceValidation:       {Key: "<ruleName>._status (pass or fail) or <ruleName>.<property>", Doc: "a validation rule's result"},
	models.SourceCollectionOutput: {Key: "<outputKey>._status or <outputKey>.<field>", Doc: "a collection mapping's result"},
	models.SourceState:            {Key: "<outputKey>.state, ._status, .reason or .attributes.<name>", Doc: "a state machine binding's result"},
}

var operatorDocs = map[string]Doc{
	models.OpEquals:       {Value: "text", Doc: "equal (case-sensitive)"},
	models.OpContains:     {Value: "text", Doc: "contains the value"},
	models.OpRegex:        {Value: "a regular expression, or a token such as uuid, email, url (validate.pattern_names() lists them)", Doc: "matches the pattern; tokens are anchored, raw patterns match anywhere"},
	models.OpExists:       {Doc: "the value is present and not empty"},
	models.OpGreaterThan:  {Value: "number", Doc: "greater than, as numbers"},
	models.OpLessThan:     {Value: "number", Doc: "less than, as numbers"},
	models.OpGTE:          {Value: "number", Doc: "greater than or equal, as numbers"},
	models.OpLTE:          {Value: "number", Doc: "less than or equal, as numbers"},
	models.OpStartsWith:   {Value: "text", Doc: "starts with the value"},
	models.OpEndsWith:     {Value: "text", Doc: "ends with the value"},
	models.OpDateEquals:   {Value: dateValue, Doc: "the date equals the value"},
	models.OpDateBefore:   {Value: dateValue, Doc: "the date is before the value"},
	models.OpDateAfter:    {Value: dateValue, Doc: "the date is after the value"},
	models.OpDateLte:      {Value: dateValue, Doc: "the date is on or before the value"},
	models.OpDateGte:      {Value: dateValue, Doc: "the date is on or after the value"},
	models.OpDateInPast:   {Doc: "the date is before now"},
	models.OpDateInFuture: {Doc: "the date is after now"},
	models.OpDateToday:    {Doc: "the date is today (UTC)"},
	models.OpDateBetween:  {Value: "from,to (each as for dateBefore), inclusive", Doc: "the date is between from and to"},
}

// SourceDocs documents every condition source, in models.ValidSources order.
func SourceDocs() []Doc { return docs(models.ValidSources(), sourceDocs) }

// OperatorDocs documents every operator, in models.ValidOperators order.
// negate: true on a condition inverts any of them.
func OperatorDocs() []Doc { return docs(models.ValidOperators(), operatorDocs) }

func docs(names []string, m map[string]Doc) []Doc {
	out := make([]Doc, 0, len(names))
	for _, n := range names {
		d := m[n]
		d.Name = n
		out = append(out, d)
	}
	return out
}
