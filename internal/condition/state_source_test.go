package condition

import (
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
)

func TestStateSource(t *testing.T) {
	data := &RequestData{StateOutput: map[string]any{
		"order": map[string]any{
			"_status": "rejected",
			"state":   "paid",
			"version": int64(3),
			"attributes": map[string]any{
				"amount": 42.0, "note": nil, "vip": true,
			},
		},
	}}
	e := NewEvaluator()
	cases := []struct {
		key, op, value string
		want           bool
	}{
		{"order._status", "eq", "rejected", true},
		{"order.state", "eq", "paid", true},
		{"order.version", "gt", "2", true},
		{"order.attributes.amount", "eq", "42", true},
		{"order.attributes.vip", "eq", "true", true},
		{"order.attributes.note", "eq", "null", true},
		{"order.attributes.note", "exists", "", true},
		{"order.attributes.missing", "exists", "", false},
		{"other._status", "exists", "", false},
	}
	for _, tc := range cases {
		cond := models.Condition{Source: models.SourceState, Key: tc.key, Operator: tc.op, Value: tc.value}
		if got := e.Evaluate(cond, data); got != tc.want {
			t.Errorf("%s %s %q = %v, want %v", tc.key, tc.op, tc.value, got, tc.want)
		}
	}
	if e.Evaluate(models.Condition{Source: models.SourceState, Key: "order.state", Operator: "exists"}, &RequestData{}) {
		t.Error("exists without state output")
	}
}
