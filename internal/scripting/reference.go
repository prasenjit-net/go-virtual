package scripting

import (
	"math/rand"
	"sort"
	"strings"

	"go.starlark.net/starlark"

	"github.com/prasenjit/go-virtual/internal/condition"
	"github.com/prasenjit/go-virtual/internal/store"
)

// BuiltinDoc describes one predeclared name or module member.
type BuiltinDoc struct {
	Name  string `json:"name"`
	Usage string `json:"usage"`
	Doc   string `json:"doc"`
}

// builtinDocs documents every name Builtins lists, except validate.is_*,
// which come from the pattern catalogue. A test fails when a builtin is
// added without an entry here.
var builtinDocs = map[string]BuiltinDoc{
	"log":            {Usage: `log("total", n)`, Doc: "writes a line to the test logs and the trace"},
	"uuid":           {Usage: `uuid()`, Doc: "a random UUID v4"},
	"now":            {Usage: `now()`, Doc: `the time: unix seconds (default), now("unix_ms"), now("iso"), now("date")`},
	"rand_int":       {Usage: `rand_int(1, 100)`, Doc: "a random int, inclusive; rand_int(n) is 0..n"},
	"rand_choice":    {Usage: `rand_choice(["a", "b"])`, Doc: "a random element"},
	"counter":        {Usage: `counter("hits", 1)`, Doc: "adds to a per-session counter and returns it; 0 reads it"},
	"base64_encode":  {Usage: `base64_encode(s)`, Doc: "base64 encode"},
	"base64_decode":  {Usage: `base64_decode(s)`, Doc: "base64 decode"},
	"hash":           {Usage: `hash("sha256", s)`, Doc: "hex digest: md5, sha1, sha256 or sha512"},
	"sleep":          {Usage: `sleep(50)`, Doc: "pauses for that many milliseconds, within the script timeout"},
	"json_parse":     {Usage: `json_parse(s)`, Doc: "parses JSON into dicts and lists"},
	"json_stringify": {Usage: `json_stringify(v)`, Doc: "serialises a value as JSON"},
	"regex_match":    {Usage: `regex_match(pattern, s)`, Doc: "whether the pattern matches anywhere in s"},
	"regex_find":     {Usage: `regex_find(pattern, s)`, Doc: "the first match, or None"},
	"regex_find_all": {Usage: `regex_find_all(pattern, s)`, Doc: "every match, as a list"},

	"store":            {Usage: `store.get("key")`, Doc: "the session store; absent when the request has no session"},
	"store.get":        {Usage: `store.get("key", default)`, Doc: "a value, or default (None)"},
	"store.set":        {Usage: `store.set("key", value)`, Doc: "sets a value"},
	"store.has":        {Usage: `store.has("key")`, Doc: "whether the key is set"},
	"store.delete":     {Usage: `store.delete("key")`, Doc: "removes a key"},
	"store.keys":       {Usage: `store.keys()`, Doc: "the keys, as a list"},
	"store.collection": {Usage: `col = store.collection("pets")`, Doc: "a session collection: col.insert(doc), col.findAll(filter), col.findOne(filter), col.update(filter, changes), col.remove(filter), col.count(filter), col.clear()"},

	"state_machine":      {Usage: `state_machine.send("order", key, "pay")`, Doc: "the request's spec's state machines; fails when the script runs without a spec"},
	"state_machine.send": {Usage: `state_machine.send(name, key, event, attributes={}, idempotency_key=None)`, Doc: "sends an event; returns the result map (_status, state, reason, attributes, ...)"},
	"state_machine.get":  {Usage: `state_machine.get(name, key)`, Doc: "reads an instance; _status is found or not_found"},

	"datetime":           {Usage: `datetime.datetime.now()`, Doc: "dates, times and durations, much like Python; strftime takes a Go layout (\"02 Jan 2006\"), not % codes"},
	"datetime.date":      {Usage: `datetime.date(2024, 1, 31)`, Doc: "a date; date.today(), date.fromisoformat(s); .year, .month, .day, .weekday(), .isoformat(), .strftime(fmt)"},
	"datetime.datetime":  {Usage: `datetime.datetime(2024, 1, 31, hour=9)`, Doc: "a date and time; datetime.now(), utcnow(), fromisoformat(s), fromtimestamp(n); .date(), .timestamp(), .isoformat(), .strftime(fmt)"},
	"datetime.timedelta": {Usage: `datetime.timedelta(days=1, hours=2)`, Doc: "a duration; add or subtract it from dates; .days, .total_seconds()"},

	"validate":               {Usage: `validate.is_email(s)`, Doc: "pattern checks; the same tokens work in regex conditions"},
	"validate.matches":       {Usage: `validate.matches(s, "uuid")`, Doc: "whether s matches a token name or a raw regex"},
	"validate.regex":         {Usage: `validate.regex(s, pattern)`, Doc: "whether s matches a raw regex"},
	"validate.pattern_names": {Usage: `validate.pattern_names()`, Doc: "every token name"},
}

// BuiltinDocs documents every name Builtins lists, in its order.
func BuiltinDocs() []BuiltinDoc {
	patterns := map[string]string{}
	for _, p := range condition.PatternCatalogue() {
		patterns["validate.is_"+slugToIdent(p.Token)] = p.Description
	}
	var out []BuiltinDoc
	for _, name := range Builtins() {
		d, ok := builtinDocs[name]
		if !ok && strings.HasPrefix(name, "validate.is_") {
			d = BuiltinDoc{Usage: name + "(s)", Doc: patterns[name]}
		}
		d.Name = name
		out = append(out, d)
	}
	return out
}

// Builtins lists the predeclared names a script can use, and each module's
// members as "module.member", sorted. It is built from the same code that
// sets up a run, so it never goes stale.
func Builtins() []string {
	predeclared := starlark.StringDict{
		"store": store.NewStoreBuiltin(nil, nil, nil),
		"log":   starlark.None, // defined per run in runner.go
	}
	injectBuiltins(predeclared, rand.New(rand.NewSource(1)), nil) //nolint:gosec // names only
	predeclared["state_machine"] = newStateMachineModule(nil)

	var names []string
	for name, v := range predeclared {
		names = append(names, name)
		if m, ok := v.(starlark.HasAttrs); ok {
			for _, attr := range m.AttrNames() {
				names = append(names, name+"."+attr)
			}
		}
	}
	sort.Strings(names)
	return names
}
