package scripting

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

type fakeMachines struct {
	sent []map[string]any
}

func (f *fakeMachines) Send(name, key, event string, attributes map[string]any, idem string) map[string]any {
	f.sent = append(f.sent, map[string]any{"name": name, "key": key, "event": event, "attributes": attributes, "idem": idem})
	if name != "order" {
		return map[string]any{"_status": "error", "reason": "not_found"}
	}
	return map[string]any{"_status": "applied", "state": "paid", "key": key}
}

func (f *fakeMachines) Get(name, key string) map[string]any {
	return map[string]any{"_status": "found", "state": "paid", "key": key, "attributes": map[string]any{"amount": int64(42)}}
}

func TestStateMachineModule(t *testing.T) {
	engine := NewScriptEngine(250)
	fm := &fakeMachines{}
	src := `
def run(req):
    r = state_machine.send("order", key=req.path("id", ""), event="pay", attributes={"amount": 42, "note": "x"}, idempotency_key="k1")
    bad = state_machine.send("nope", "o-1", "pay")
    o = state_machine.get("order", key="o-1")
    return {"status": r["_status"], "state": r["state"], "bad": bad["_status"], "amount": o["attributes"]["amount"]}
`
	out, _, _, err := engine.RunSource(context.Background(), src, 0, &ScriptInput{Path: map[string]string{"id": "o-1"}, Machines: fm})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"status": "applied", "state": "paid", "bad": "error", "amount": int64(42)}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("output %#v, want %#v", out, want)
	}
	if len(fm.sent) != 2 {
		t.Fatalf("sent %d events, want 2", len(fm.sent))
	}
	first := fm.sent[0]
	if first["key"] != "o-1" || first["event"] != "pay" || first["idem"] != "k1" ||
		!reflect.DeepEqual(first["attributes"], map[string]any{"amount": int64(42), "note": "x"}) {
		t.Fatalf("first event %#v", first)
	}
	if fm.sent[1]["attributes"] != nil && len(fm.sent[1]["attributes"].(map[string]any)) != 0 {
		t.Fatalf("an event without attributes sent %#v", fm.sent[1]["attributes"])
	}
}

func TestStateMachineModuleErrors(t *testing.T) {
	engine := NewScriptEngine(250)
	cases := []struct {
		name, src, want string
		machines        Machines
	}{
		{"no spec", `
def run(req):
    return state_machine.get("order", "o-1")
`, "no spec here", nil},
		{"missing key", `
def run(req):
    return state_machine.send("order", event="pay")
`, "missing argument for key", &fakeMachines{}},
		{"attributes not a dict", `
def run(req):
    return state_machine.send("order", "o-1", "pay", attributes=[1])
`, "attributes", &fakeMachines{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := engine.RunSource(context.Background(), tc.src, 0, &ScriptInput{Machines: tc.machines})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want one containing %q", err, tc.want)
			}
		})
	}
}
