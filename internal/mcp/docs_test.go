package mcp

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/scripting"
	"github.com/prasenjit/go-virtual/internal/template"
)

// The docs drift tests: the guides are made from docs/*.html, so what the
// code supports must be in them. Each fails with the names to document.

func readDoc(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../docs/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func missingWords(doc string, names []string) []string {
	var missing []string
	for _, n := range names {
		if !regexp.MustCompile(`(^|[^\w.])` + regexp.QuoteMeta(n) + `\b`).MatchString(doc) {
			missing = append(missing, n)
		}
	}
	return missing
}

func TestDocsListTemplateFunctionsAndOperators(t *testing.T) {
	doc := readDoc(t, "templating.html")
	if m := missingWords(doc, template.FuncNames()); len(m) > 0 {
		t.Errorf("docs/templating.html does not mention template functions %v", m)
	}
	if m := missingWords(doc, models.ValidOperators()); len(m) > 0 {
		t.Errorf("docs/templating.html does not mention condition operators %v", m)
	}
	if m := missingWords(doc, models.ValidSources()); len(m) > 0 {
		t.Errorf("docs/templating.html does not mention condition sources %v", m)
	}
}

func TestDocsListStarlarkBuiltins(t *testing.T) {
	doc := regexp.MustCompile(`<[^>]+>`).ReplaceAllString(readDoc(t, "scripting.html"), "")
	var names []string
	for _, n := range scripting.Builtins() {
		if strings.HasPrefix(n, "validate.is_") {
			n = strings.TrimPrefix(n, "validate.") // the is_<token> helpers are listed once
		}
		names = append(names, n)
	}
	if m := missingWords(doc, names); len(m) > 0 {
		t.Errorf("docs/scripting.html does not mention Starlark builtins %v", m)
	}
}

// req is an object with methods; indexing it fails at run time.
func TestDocsDoNotIndexReq(t *testing.T) {
	bad := regexp.MustCompile(`req\[(<span class="str">)?\\?"`)
	for _, name := range []string{"scripting.html", "sessions-and-store.html", "admin-ui.html", "state-machines.html", "collection-mappings.html"} {
		if loc := bad.FindStringIndex(readDoc(t, name)); loc != nil {
			t.Errorf("docs/%s indexes req (use req.path(...), req.body(...)): %q", name, readDoc(t, name)[loc[0]:min(loc[1]+40, len(readDoc(t, name)))])
		}
	}
}

func TestDocsListMCPToolsAndConfig(t *testing.T) {
	f := newFixture(t, Options{})
	res, err := f.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var tools []string
	for _, tool := range res.Tools {
		tools = append(tools, tool.Name)
	}
	if m := missingWords(readDoc(t, "mcp.html"), tools); len(m) > 0 {
		t.Errorf("docs/mcp.html does not list tools %v", m)
	}
	var promptNames []string
	for _, p := range prompts {
		promptNames = append(promptNames, p.name)
	}
	if m := missingWords(readDoc(t, "mcp.html"), promptNames); len(m) > 0 {
		t.Errorf("docs/mcp.html does not list prompts %v", m)
	}
	cfg := readDoc(t, "configuration.html")
	if m := missingWords(cfg, []string{"mcp.enabled", "mcp.token", "mcp.readOnly", "mcp.allowedOrigins", "mcp.allowProxyRequests"}); len(m) > 0 {
		t.Errorf("docs/configuration.html does not document %v", m)
	}
}
