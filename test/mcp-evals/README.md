# MCP evals

Tasks an agent should be able to do through go-virtual's MCP server, each
checked with real requests afterwards. They test the whole loop: the
server instructions, the guides, the tool descriptions, the warnings and
the test requests. Run them before a release and after changing
`internal/mcp/instructions.go`, `internal/mcp/guides/` or a tool. They
are not run in CI: they need a model.

```bash
test/mcp-evals/run.sh                 # every task
test/mcp-evals/run.sh state-machine   # one task
```

For each task, `run.sh` starts a memory-storage server with MCP on, loads
the task's specs through the admin API, runs the prompt with `claude -p`
and only the go-virtual MCP server, then runs the task's checks. A failing
task prints where the agent transcript is.

## Files

- `tasks.json`: the tasks. Each has a `prompt` (what a user would type),
  `specs` to load first, and `checks`: requests with the expected `status`
  (or `statusIn`), `bodyContains`, `minDurationMs`, a `session`, and
  `capture` to reuse a response value as `{{name}}` in later paths.
- `specs/`: specs only the evals use; others come from `test/`.
- `main.go`: `list`, `prompt`, `setup`, `check`, and `backend` (the fake
  backend at 127.0.0.1:19099 that the proxy task forwards to).

Write a new task as a user would ask, without naming tools, and check the
behaviour rather than the configuration: there is more than one right way
to configure most things.
