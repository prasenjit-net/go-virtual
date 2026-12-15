package template

import "testing"

func TestProcessState(t *testing.T) {
	e := NewEngine()
	ctx := &Context{StateOutput: map[string]any{
		"order": map[string]any{
			"_status": "applied", "state": "paid", "version": int64(2),
			"attributes": map[string]any{"amount": 42.0, "ratio": 0.5},
		},
	}}
	got := e.Process(`{{.State.order._status}} {{.State.order.state}} v{{.State.order.version}} {{.State.order.attributes.amount}} {{.State.order.attributes.ratio}}`, ctx)
	if want := "applied paid v2 42 0.5"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
