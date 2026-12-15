// Command mcp-evals supports the MCP eval suite (see README.md): it lists
// the tasks, prints a task's prompt, loads its specs into a server, checks
// the outcome with real requests, and serves the fake backend the proxy
// task forwards to. run.sh drives it; it is not part of CI.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type task struct {
	ID     string  `json:"id"`
	Prompt string  `json:"prompt"`
	Specs  []spec  `json:"specs"`
	Checks []check `json:"checks"`
}

type spec struct {
	File     string `json:"file"`
	BasePath string `json:"basePath"`
}

type check struct {
	Method        string            `json:"method"`
	Path          string            `json:"path"`
	Headers       map[string]string `json:"headers"`
	Body          string            `json:"body"`
	Session       string            `json:"session"`
	Status        int               `json:"status"`
	StatusIn      []int             `json:"statusIn"`
	BodyContains  []string          `json:"bodyContains"`
	MinDurationMs int64             `json:"minDurationMs"`
	// Capture saves values from a JSON response (name → dot path) for
	// later checks, which use them as {{name}}.
	Capture map[string]string `json:"capture"`
}

const sessionHeader = "X-Virtual-Session-Id"

func main() {
	if len(os.Args) < 2 {
		fail("usage: mcp-evals list | prompt <task> | setup <task> | check <task> | backend <addr>  [-server URL]")
	}
	cmd, args := os.Args[1], os.Args[2:]
	if cmd == "list" {
		for _, t := range loadTasks() {
			fmt.Println(t.ID)
		}
		return
	}
	if len(args) == 0 {
		fail(cmd + " needs an argument")
	}
	name := args[0]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	server := fs.String("server", "http://127.0.0.1:18190", "the go-virtual server")
	_ = fs.Parse(args[1:])

	switch cmd {
	case "backend":
		serveBackend(name)
	case "prompt":
		fmt.Println(find(name).Prompt)
	case "setup":
		for _, s := range find(name).Specs {
			if err := createSpec(*server, s); err != nil {
				fail(err.Error())
			}
		}
	case "check":
		if !runChecks(*server, find(name)) {
			os.Exit(1)
		}
	default:
		fail("unknown command " + cmd)
	}
}

func dir() string {
	if d := os.Getenv("MCP_EVALS_DIR"); d != "" {
		return d
	}
	return "test/mcp-evals"
}

func loadTasks() []task {
	b, err := os.ReadFile(filepath.Join(dir(), "tasks.json"))
	if err != nil {
		fail(err.Error())
	}
	var tasks []task
	if err := json.Unmarshal(b, &tasks); err != nil {
		fail("tasks.json: " + err.Error())
	}
	return tasks
}

func find(id string) task {
	for _, t := range loadTasks() {
		if t.ID == id {
			return t
		}
	}
	fail("no task " + id)
	return task{}
}

func createSpec(server string, s spec) error {
	content, err := os.ReadFile(filepath.Join(dir(), s.File))
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"content": string(content), "basePath": s.BasePath})
	resp, err := http.Post(server+"/_api/specs", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("create spec %s: %d %s", s.File, resp.StatusCode, b)
	}
	return nil
}

func runChecks(server string, t task) bool {
	vars := map[string]string{}
	ok := true
	for i, c := range t.Checks {
		path := c.Path
		for k, v := range vars {
			path = strings.ReplaceAll(path, "{{"+k+"}}", v)
		}
		label := fmt.Sprintf("%s check %d: %s %s", t.ID, i+1, c.Method, path)
		if err := runCheck(server, path, c, vars); err != nil {
			fmt.Printf("FAIL %s: %v\n", label, err)
			ok = false
			continue
		}
		fmt.Printf("ok   %s\n", label)
	}
	return ok
}

func runCheck(server, path string, c check, vars map[string]string) error {
	req, err := http.NewRequest(c.Method, server+path, strings.NewReader(c.Body))
	if err != nil {
		return err
	}
	if c.Body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	if c.Session != "" {
		req.Header.Set(sessionHeader, c.Session)
	}
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	elapsed := time.Since(start)

	var problems []string
	switch {
	case c.Status != 0 && resp.StatusCode != c.Status:
		problems = append(problems, fmt.Sprintf("status %d, want %d", resp.StatusCode, c.Status))
	case len(c.StatusIn) > 0 && !contains(c.StatusIn, resp.StatusCode):
		problems = append(problems, fmt.Sprintf("status %d, want one of %v", resp.StatusCode, c.StatusIn))
	}
	for _, want := range c.BodyContains {
		if !strings.Contains(string(body), want) {
			problems = append(problems, fmt.Sprintf("body lacks %q", want))
		}
	}
	if c.MinDurationMs > 0 && elapsed < time.Duration(c.MinDurationMs)*time.Millisecond {
		problems = append(problems, fmt.Sprintf("answered in %v, want at least %dms", elapsed, c.MinDurationMs))
	}
	for name, p := range c.Capture {
		v, err := lookup(body, p)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		vars[name] = v
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s (body: %.200s)", strings.Join(problems, "; "), body)
	}
	return nil
}

// lookup reads a dot path from a JSON document.
func lookup(body []byte, path string) (string, error) {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return "", errors.New("body is not JSON, cannot capture " + path)
	}
	for _, part := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return "", errors.New("no " + path + " in the body")
		}
		if v, ok = m[part]; !ok {
			return "", errors.New("no " + path + " in the body")
		}
	}
	if s, ok := v.(string); ok {
		return s, nil
	}
	b, _ := json.Marshal(v)
	return string(b), nil
}

func contains(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// serveBackend answers every request with a JSON body that names it, for
// the proxy task.
func serveBackend(addr string) {
	srv := &http.Server{Addr: addr, ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"source": "from-backend", "method": r.Method, "path": r.URL.Path})
	})}
	fail(srv.ListenAndServe().Error())
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "mcp-evals:", msg)
	os.Exit(2)
}
