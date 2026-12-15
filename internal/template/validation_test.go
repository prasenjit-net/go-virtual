package template

import (
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
)

// The docs read a rule's result as .Validation.<name>._status; .status is
// kept for older templates.
func TestValidationStatusInTemplates(t *testing.T) {
	ctx := &Context{ValidationOutput: map[string]*models.ValidationResult{
		"auth": {Status: "fail", Properties: map[string]string{"error": "no token"}},
	}}
	got, err := NewEngine().RenderBodyTemplate(`{{.Validation.auth._status}} {{.Validation.auth.status}} {{.Validation.auth.error}}`, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got != "fail fail no token" {
		t.Fatalf("rendered %q", got)
	}
}
