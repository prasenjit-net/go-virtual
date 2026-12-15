package condition

import (
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
)

func TestReferenceComplete(t *testing.T) {
	check := func(kind string, names []string, m map[string]Doc) {
		seen := map[string]bool{}
		for _, n := range names {
			seen[n] = true
			if m[n].Doc == "" {
				t.Errorf("%s %s is not documented", kind, n)
			}
		}
		for n := range m {
			if !seen[n] {
				t.Errorf("documented %s %s does not exist", kind, n)
			}
		}
	}
	check("source", models.ValidSources(), sourceDocs)
	check("operator", models.ValidOperators(), operatorDocs)
}
