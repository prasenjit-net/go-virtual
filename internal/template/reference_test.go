package template

import (
	"reflect"
	"strings"
	"testing"
)

// Every template function is documented, and every documented one exists.
func TestFuncDocsComplete(t *testing.T) {
	names := map[string]bool{}
	for _, n := range FuncNames() {
		names[n] = true
		if _, ok := funcDocs[n]; !ok {
			t.Errorf("template function %s has no entry in funcDocs", n)
		}
	}
	for n, d := range funcDocs {
		if !names[n] {
			t.Errorf("funcDocs documents %s, which is not a template function", n)
		}
		if d.Doc == "" || !strings.Contains(d.Usage, n) {
			t.Errorf("%s: usage %q / doc %q", n, d.Usage, d.Doc)
		}
		if _, ok := groupRank[d.Group]; !ok {
			t.Errorf("%s: unknown group %q", n, d.Group)
		}
	}
}

// Every TemplateData field is documented.
func TestDataDocsComplete(t *testing.T) {
	documented := map[string]bool{}
	for _, d := range dataDocs {
		documented[d.Name] = true
	}
	typ := reflect.TypeFor[TemplateData]()
	for i := range typ.NumField() {
		if name := typ.Field(i).Name; !documented[name] {
			t.Errorf("TemplateData.%s is not in dataDocs", name)
		}
	}
	if len(dataDocs) != typ.NumField() {
		t.Errorf("dataDocs has %d entries for %d fields", len(dataDocs), typ.NumField())
	}
}
