# Templates through MCP

Response bodies and header values are Go templates, rendered per request. The most used:

- Request: `{{.Path.id}}`, `{{.Query.page}}`, `{{.Header.authorization}}` (lower-case key), `{{.Body.user.name}}`, `{{.RawBody}}`, `{{.Method}}`.
- Generated: `{{random "uuid"}}`, `{{random "int(1,100)"}}`, `{{faker "name.full"}}`, `{{faker "email"}}` (faker is seeded by the request path and query, so the same URL gives the same data).
- Pipeline output: `{{.Script.<outputKey>.<field>}}`, `{{.Collection.<outputKey>.<field>}}`, `{{.Validation.<ruleName>._status}}`, `{{.State.<outputKey>.state}}`; `{{toJSON .Script.key}}` writes a whole value as JSON.
- Logic: `{{if eq .Query.mode "full"}}...{{else}}...{{end}}`, `{{range $i, $_ := times 3}}{{if $i}},{{end}}{...}{{end}}`.

In a JSON body, quote string values yourself: `"name": "{{faker "name.first"}}"`, but `"id": {{.Path.id}}` for numbers. A body that does not parse as a template is still stored, with a warning, and is sent with only `{{var}}` placeholders replaced.
