package scripting

import (
	"slices"
	"testing"
)

// Every builtin is documented, and every documented name exists.
func TestBuiltinDocsComplete(t *testing.T) {
	names := Builtins()
	for _, d := range BuiltinDocs() {
		if d.Doc == "" || d.Usage == "" {
			t.Errorf("builtin %s is not documented", d.Name)
		}
	}
	for name := range builtinDocs {
		if !slices.Contains(names, name) {
			t.Errorf("builtinDocs documents %s, which scripts cannot use", name)
		}
	}
	for _, want := range []string{"log", "store.collection", "state_machine.send", "validate.is_email"} {
		if !slices.Contains(names, want) {
			t.Errorf("Builtins lacks %s", want)
		}
	}
}
