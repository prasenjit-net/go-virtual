package scripting

import (
	"fmt"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
)

// Machines is what the state_machine module reaches: the state machines of
// the spec a script runs for, by name, in the request's scope. Results are
// the maps bindings put in .State, so they always have _status.
// statemachine.ScriptMachines implements it.
type Machines interface {
	Send(name, key, event string, attributes map[string]any, idempotencyKey string) map[string]any
	Get(name, key string) map[string]any
}

// newStateMachineModule returns the "state_machine" module:
//
//	r = state_machine.send("order", key=req["path"]["id"], event="pay", attributes={"amount": 42})
//	if r["_status"] == "rejected": ...
//	o = state_machine.get("order", key="o-123")
//
// With no machines (a script tested without a spec), every call fails.
func newStateMachineModule(m Machines) *starlarkstruct.Module {
	unavailable := func(fn string) error {
		return fmt.Errorf("state_machine.%s: no spec here; test the script with a spec to use its state machines", fn)
	}
	return &starlarkstruct.Module{
		Name: "state_machine",
		Members: starlark.StringDict{
			"send": starlark.NewBuiltin("state_machine.send", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
				var name, key, event, idem string
				var attrs *starlark.Dict
				if err := starlark.UnpackArgs(b.Name(), args, kwargs,
					"name", &name, "key", &key, "event", &event, "attributes?", &attrs, "idempotency_key?", &idem); err != nil {
					return nil, err
				}
				if m == nil {
					return nil, unavailable("send")
				}
				var goAttrs map[string]any
				if attrs != nil {
					// Keys that are not strings become strings, as everywhere in scripts.
					goAttrs, _ = StarToGo(attrs).(map[string]any)
				}
				return GoToStar(m.Send(name, key, event, goAttrs, idem)), nil
			}),
			"get": starlark.NewBuiltin("state_machine.get", func(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
				var name, key string
				if err := starlark.UnpackArgs(b.Name(), args, kwargs, "name", &name, "key", &key); err != nil {
					return nil, err
				}
				if m == nil {
					return nil, unavailable("get")
				}
				return GoToStar(m.Get(name, key)), nil
			}),
		},
	}
}
