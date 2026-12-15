package mcp

import (
	"fmt"
	"strings"

	"github.com/prasenjit/go-virtual/internal/condition"
	"github.com/prasenjit/go-virtual/internal/scripting"
	"github.com/prasenjit/go-virtual/internal/template"
)

// referenceGuide is the "reference" topic: tables generated from the code
// that runs templates, conditions and scripts, so they list exactly what
// this server supports. Each registry has a test that fails when an entry
// lacks documentation.
func referenceGuide() string {
	var b strings.Builder
	b.WriteString("# Reference\n\nGenerated from this server's code: everything listed works here, and nothing else does. Read a part with section, e.g. section \"Condition operators\".\n")

	b.WriteString("\n## Template data\n\n| Field | Example | What |\n|---|---|---|\n")
	for _, d := range template.DataDocs() {
		row(&b, "."+d.Name, d.Usage, d.Doc)
	}

	b.WriteString("\n## Template functions\n\nArguments come first and the piped value last, so `{{.Query.q | default \"x\"}}` works.\n\n| Function | Example | What |\n|---|---|---|\n")
	for _, d := range template.FuncDocs() {
		row(&b, d.Name, d.Usage, d.Doc)
	}

	b.WriteString("\n## Condition sources\n\n| Source | Key | What |\n|---|---|---|\n")
	for _, d := range condition.SourceDocs() {
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", d.Name, cell(d.Key), cell(d.Doc))
	}

	b.WriteString("\n## Condition operators\n\n`negate: true` inverts any operator. Date operators read the value with `format` (a Go layout) when set, else common layouts.\n\n| Operator | Value | True when |\n|---|---|---|\n")
	for _, d := range condition.OperatorDocs() {
		value := d.Value
		if value == "" {
			value = "(none)"
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", d.Name, cell(value), cell(d.Doc))
	}

	b.WriteString("\n## Regex tokens\n\nUse a token name as the value of a `regex` condition, or with `validate.matches` / `validate.is_<token>` in scripts. Tokens match the whole value.\n\n| Token | Matches |\n|---|---|\n")
	for _, p := range condition.PatternCatalogue() {
		fmt.Fprintf(&b, "| `%s` | %s |\n", p.Token, cell(p.Description))
	}

	b.WriteString("\n## Starlark builtins\n\nA script defines `def run(req):` and returns a dict. `req.path(name, default)`, `req.query(...)`, `req.header(...)` and `req.body(path, default)` read the request.\n\n| Name | Example | What |\n|---|---|---|\n")
	for _, d := range scripting.BuiltinDocs() {
		row(&b, d.Name, d.Usage, d.Doc)
	}
	return b.String()
}

func row(b *strings.Builder, name, usage, doc string) {
	fmt.Fprintf(b, "| `%s` | `%s` | %s |\n", name, strings.ReplaceAll(usage, "|", `\|`), cell(doc))
}

func cell(s string) string { return strings.ReplaceAll(s, "|", `\|`) }
