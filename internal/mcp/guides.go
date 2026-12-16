package mcp

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prasenjit/go-virtual/internal/admin"
)

// The guides are the product docs (docs/*.html, embedded in the binary and
// served at /_docs) turned into markdown, each led by a short MCP preface
// with tool-call examples (guides/*.md). One source of truth: the docs.

//go:embed guides/*.md
var prefaces embed.FS

// topic is one guide.
type topic struct {
	name        string
	title       string
	description string
	preface     string        // guides/<preface>.md, or ""
	doc         string        // docs/<doc>, or ""
	only        []string      // keep only doc sections whose heading starts with one of these
	skip        []string      // drop doc sections whose heading starts with one of these
	generate    func() string // the whole guide, made from code
}

var topics = []topic{
	{name: "workflow", title: "Working through MCP", preface: "workflow",
		description: "The configure-then-test loop, with complete worked examples. Read first."},
	{name: "specs-and-responses", title: "Specs and responses", preface: "responses", doc: "specs-and-responses.html",
		description: "Specs, operations, response configs, priorities, tags, example fallback, recording."},
	{name: "templating", title: "Templates", preface: "templating", doc: "templating.html",
		skip:        []string{"Conditions", "Condition"},
		description: "Response body and header templates: request data, helpers, random and faker data, pipeline output."},
	{name: "conditions", title: "Conditions", preface: "conditions", doc: "templating.html",
		only:        []string{"Conditions", "Condition", "Examples"},
		description: "Condition sources and operators for response matching and mode policies."},
	{name: "scripting", title: "Starlark scripts", preface: "scripting", doc: "scripting.html",
		description: "Scripts, bindings and output keys; the store, collection and state_machine modules."},
	{name: "collection-mappings", title: "Collection mappings", preface: "collections", doc: "collection-mappings.html",
		description: "No-code CRUD on session-backed collections: operations, filter and data rules, output."},
	{name: "collection-responses", title: "Collection responses", doc: "collection-responses.html",
		description: "Response configs of kind collection: selection, the primary and additional mappers, how the OpenAPI template is filled, overrides and defaults."},
	{name: "validation-rules", title: "Validation rules", preface: "validation", doc: "validation-rules.html",
		description: "Named AND/OR/NOT checks that run before matching and expose pass/fail and properties."},
	{name: "state-machines", title: "State machines", preface: "statemachines", doc: "state-machines.html",
		description: "Stateful flows: machines, transitions, guards, bindings, instances and seeds."},
	{name: "proxy-and-recording", title: "Proxy and recording", doc: "proxy-mode.html",
		description: "Forwarding to a real backend, mode policy conditions and recorded responses."},
	{name: "ai-mode", title: "AI mode", doc: "ai-mode.html",
		description: "AI answers for unmatched requests: providers, AI conditions, recorded AI responses and AI scenarios."},
	{name: "sessions-and-store", title: "Sessions and store", doc: "sessions-and-store.html",
		description: "Per-client sessions and the global key/value store."},
	{name: "tracing", title: "Tracing", doc: "tracing-and-metrics.html",
		description: "Traces, schema checks and metrics."},
	{name: "reference", title: "Reference tables", generate: referenceGuide,
		description: "Every template field and function, condition source and operator, regex token and Starlark builtin this server supports, generated from its code."},
}

type guides struct {
	docs  fs.FS
	mu    sync.Mutex
	cache map[string]string
}

type getGuideInput struct {
	Topic   string `json:"topic,omitempty" jsonschema:"the guide to read; leave out to list the topics"`
	Section string `json:"section,omitempty" jsonschema:"only the section whose heading starts with this (case-insensitive), e.g. Faker"`
}

type topicRef struct {
	Topic       string `json:"topic"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

func (s *server) addGuides() {
	g := &guides{docs: s.opts.Docs, cache: map[string]string{}}
	names := make([]any, len(topics))
	for i, t := range topics {
		names[i] = t.name
	}
	addTool(s, toolSpec{
		name:        "get_guide",
		title:       "Read a guide",
		readOnly:    true,
		description: "How go-virtual works, with examples: call it before writing templates, conditions, scripts, collection mappings, validation rules or state machines. Without a topic it lists the topics; section narrows a long guide.",
		schema:      inputSchema[getGuideInput](map[string][]any{"topic": names}),
	}, func(_ context.Context, in getGuideInput) (any, error) {
		if in.Topic == "" {
			return map[string]any{"topics": topicList()}, nil
		}
		text, err := g.read(in.Topic)
		if err != nil {
			return nil, err
		}
		if in.Section != "" {
			text, err = section(text, in.Section)
			if err != nil {
				return nil, err
			}
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}, nil
	})

	for _, t := range topics {
		t := t
		uri := "govirtual://guides/" + t.name
		s.sdk.AddResource(&sdk.Resource{
			URI: uri, Name: t.name, Title: t.title, Description: t.description, MIMEType: "text/markdown",
		}, func(context.Context, *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
			text, err := g.read(t.name)
			if err != nil {
				return nil, err
			}
			return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{URI: uri, MIMEType: "text/markdown", Text: text}}}, nil
		})
	}
}

func topicList() []topicRef {
	out := make([]topicRef, len(topics))
	for i, t := range topics {
		out[i] = topicRef{Topic: t.name, Title: t.title, Description: t.description}
	}
	return out
}

// read returns topic name's guide.
func (g *guides) read(name string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if text, ok := g.cache[name]; ok {
		return text, nil
	}
	var t *topic
	for i := range topics {
		if topics[i].name == name {
			t = &topics[i]
		}
	}
	if t == nil {
		var names []string
		for _, t := range topics {
			names = append(names, t.name)
		}
		return "", admin.NotFound("No guide " + name + "; topics: " + strings.Join(names, ", "))
	}
	var b strings.Builder
	if t.generate != nil {
		b.WriteString(t.generate())
	}
	if t.preface != "" {
		data, err := prefaces.ReadFile("guides/" + t.preface + ".md")
		if err != nil {
			return "", err
		}
		b.Write(data)
	}
	if t.doc != "" {
		doc, err := g.doc(t)
		if err != nil {
			return "", err
		}
		if b.Len() > 0 {
			b.WriteString("\n---\n\n# Reference (from the go-virtual docs)\n\n")
		}
		b.WriteString(doc)
	}
	text := b.String()
	g.cache[name] = text
	return text, nil
}

func (g *guides) doc(t *topic) (string, error) {
	if g.docs == nil {
		return "(The reference docs are not built into this server; see the go-virtual docs.)\n", nil
	}
	f, err := g.docs.Open(t.doc)
	if err != nil {
		return "", fmt.Errorf("guide %s: %w", t.name, err)
	}
	defer func() { _ = f.Close() }()
	md, err := docToMarkdown(f)
	if err != nil {
		return "", fmt.Errorf("guide %s: %w", t.name, err)
	}
	if len(t.only) == 0 && len(t.skip) == 0 {
		return md, nil
	}
	head, parts := splitSections(md)
	var b strings.Builder
	if len(t.only) == 0 {
		b.WriteString(head)
	}
	for _, p := range parts {
		keep := len(t.only) == 0 || hasAnyPrefix(p.heading, t.only)
		if keep && !hasAnyPrefix(p.heading, t.skip) {
			b.WriteString(p.text)
		}
	}
	return b.String(), nil
}

type mdSection struct {
	heading string
	text    string
}

// splitSections splits md at its "## " headings.
func splitSections(md string) (head string, parts []mdSection) {
	lines := strings.SplitAfter(md, "\n")
	var cur *mdSection
	var hb strings.Builder
	inCode := false
	for _, line := range lines {
		if strings.HasPrefix(line, "```") {
			inCode = !inCode
		}
		if !inCode && strings.HasPrefix(line, "## ") {
			parts = append(parts, mdSection{heading: strings.TrimSpace(strings.TrimPrefix(line, "## "))})
			cur = &parts[len(parts)-1]
		}
		if cur == nil {
			hb.WriteString(line)
		} else {
			cur.text += line
		}
	}
	return hb.String(), parts
}

// section returns the "##" section of md whose heading starts with prefix.
func section(md, prefix string) (string, error) {
	_, parts := splitSections(md)
	var headings []string
	for _, p := range parts {
		if strings.HasPrefix(strings.ToLower(p.heading), strings.ToLower(prefix)) {
			return p.text, nil
		}
		headings = append(headings, p.heading)
	}
	sort.Strings(headings)
	return "", admin.NotFound("No section starting with " + prefix + "; sections: " + strings.Join(headings, "; "))
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
