package template

import "sort"

// FuncDoc describes one template function for the generated reference.
type FuncDoc struct {
	Name  string `json:"name"`
	Usage string `json:"usage"` // how a template calls it
	Doc   string `json:"doc"`
	Group string `json:"group"`
}

// funcDocs documents every function in the template func map. A test
// fails when a function is added without an entry here.
var funcDocs = map[string]FuncDoc{
	// request
	"path":    {Usage: `{{path "id"}}`, Doc: "a path parameter (same as .Path.id)", Group: "request"},
	"query":   {Usage: `{{query "page"}}`, Doc: "the first value of a query parameter, case-insensitive (same as .Query.page)", Group: "request"},
	"header":  {Usage: `{{header "X-Role"}}`, Doc: "a request header, case-insensitive", Group: "request"},
	"body":    {Usage: `{{body "user.name"}}`, Doc: "a gjson path into the request body; no path gives the whole body", Group: "request"},
	"rawBody": {Usage: `{{rawBody}}`, Doc: "the request body as sent", Group: "request"},
	"env":     {Usage: `{{env "NAME"}}`, Doc: "always empty: environment variables are not exposed to templates", Group: "request"},
	// pipeline and state
	"script":  {Usage: `{{script "calc.total"}}`, Doc: "a dot path into script output (same as .Script.calc.total)", Group: "pipeline"},
	"store":   {Usage: `{{store "key"}}`, Doc: "a key from the session store; empty without a session", Group: "pipeline"},
	"counter": {Usage: `{{counter "orders"}}`, Doc: "increments a per-session counter and returns the new value", Group: "pipeline"},
	// generated data
	"random":    {Usage: `{{random "uuid"}}, {{random "int" 1 100}}`, Doc: "random data: uuid, int, float, bool, string, hex, alphanumeric, email, name, ... (see get_guide templating)", Group: "generated"},
	"faker":     {Usage: `{{faker "name.full"}}, {{faker "address.city"}}`, Doc: "realistic fake data by category.field (see get_guide templating)", Group: "generated"},
	"timestamp": {Usage: `{{timestamp "iso"}}`, Doc: "the current time: unix (default), unixMilli, unixNano, iso, date, time, datetime, year, month, ...", Group: "generated"},
	"now":       {Usage: `{{now | dateFmt "2006-01-02"}}`, Doc: "the current UTC time, for dateFmt", Group: "generated"},
	// strings
	"lower":      {Usage: `{{lower .Query.q}}`, Doc: "lower case", Group: "string"},
	"upper":      {Usage: `{{upper .Query.q}}`, Doc: "upper case", Group: "string"},
	"trim":       {Usage: `{{trim .Body.name}}`, Doc: "strips surrounding white space", Group: "string"},
	"trimPrefix": {Usage: `{{trimPrefix "Bearer " (header "Authorization")}}`, Doc: "removes a prefix", Group: "string"},
	"trimSuffix": {Usage: `{{trimSuffix ".json" .Path.file}}`, Doc: "removes a suffix", Group: "string"},
	"replace":    {Usage: `{{replace "-" "_" .Path.id}}`, Doc: "replaces every old with new: replace old new s", Group: "string"},
	"truncate":   {Usage: `{{truncate 10 .Body.text}}`, Doc: "the first n characters", Group: "string"},
	"default":    {Usage: `{{default "guest" .Query.user}}`, Doc: "the fallback when the value is empty: default fallback value", Group: "string"},
	"coalesce":   {Usage: `{{coalesce .Query.a .Query.b "none"}}`, Doc: "the first non-empty argument", Group: "string"},
	"contains":   {Usage: `{{if contains "admin" .Query.roles}}`, Doc: "whether s contains substr: contains substr s", Group: "string"},
	"hasPrefix":  {Usage: `{{if hasPrefix "v1" .Path.version}}`, Doc: "whether s starts with prefix: hasPrefix prefix s", Group: "string"},
	"hasSuffix":  {Usage: `{{if hasSuffix ".png" .Path.file}}`, Doc: "whether s ends with suffix: hasSuffix suffix s", Group: "string"},
	"split":      {Usage: `{{range split "," .Query.ids}}`, Doc: "splits s on sep: split sep s", Group: "string"},
	"join":       {Usage: `{{join "," (split ";" .Query.ids)}}`, Doc: "joins a string list with sep: join sep list", Group: "string"},
	"repeat":     {Usage: `{{repeat 3 "ab"}}`, Doc: "s repeated n times: repeat n s", Group: "string"},
	"indent":     {Usage: `{{indent 2 .Body.text}}`, Doc: "prefixes every line with n spaces: indent n s", Group: "string"},
	"printf":     {Usage: `{{printf "%05d" (toInt .Path.id)}}`, Doc: "fmt.Sprintf", Group: "string"},
	"b64enc":     {Usage: `{{b64enc .Body.secret}}`, Doc: "base64 encode", Group: "string"},
	"b64dec":     {Usage: `{{b64dec .Header.token}}`, Doc: "base64 decode; empty when invalid", Group: "string"},
	"urlEnc":     {Usage: `{{urlEnc .Query.q}}`, Doc: "URL query escape", Group: "string"},
	"urlDec":     {Usage: `{{urlDec .Query.q}}`, Doc: "URL query unescape", Group: "string"},
	"md5":        {Usage: `{{md5 .Body.email}}`, Doc: "hex MD5 digest", Group: "string"},
	"sha256":     {Usage: `{{sha256 .Body.email}}`, Doc: "hex SHA-256 digest", Group: "string"},
	// numbers
	"add":     {Usage: `{{add .Body.a 1}}`, Doc: "a + b (numbers or numeric strings)", Group: "math"},
	"sub":     {Usage: `{{sub .Body.a 1}}`, Doc: "a - b", Group: "math"},
	"mul":     {Usage: `{{mul .Body.qty .Body.price}}`, Doc: "a * b", Group: "math"},
	"div":     {Usage: `{{div .Body.total 2}}`, Doc: "a / b; 0 when b is 0", Group: "math"},
	"mod":     {Usage: `{{mod .Path.id 2}}`, Doc: "integer a % b; 0 when b is 0", Group: "math"},
	"abs":     {Usage: `{{abs .Body.delta}}`, Doc: "absolute value", Group: "math"},
	"min":     {Usage: `{{min .Body.a .Body.b}}`, Doc: "the smaller of two numbers", Group: "math"},
	"max":     {Usage: `{{max .Body.a .Body.b}}`, Doc: "the larger of two numbers", Group: "math"},
	"ceil":    {Usage: `{{ceil .Body.x}}`, Doc: "rounds up", Group: "math"},
	"floor":   {Usage: `{{floor .Body.x}}`, Doc: "rounds down", Group: "math"},
	"round":   {Usage: `{{round .Body.x}}`, Doc: "rounds to the nearest whole number", Group: "math"},
	"toInt":   {Usage: `{{toInt .Query.page}}`, Doc: "converts to an integer", Group: "math"},
	"toFloat": {Usage: `{{toFloat .Query.price}}`, Doc: "converts to a float", Group: "math"},
	// iteration
	"times": {Usage: `{{range $i := times 3}}`, Doc: "0 .. n-1, for a loop", Group: "iteration"},
	"seq":   {Usage: `{{range seq 1 5}}`, Doc: "start .. end inclusive; empty when end < start", Group: "iteration"},
	"list":  {Usage: `{{$l := list "a" "b"}}`, Doc: "a list of its arguments", Group: "iteration"},
	"first": {Usage: `{{first $l}}`, Doc: "a list's first element; empty for an empty list", Group: "iteration"},
	"last":  {Usage: `{{last $l}}`, Doc: "a list's last element; empty for an empty list", Group: "iteration"},
	"len":   {Usage: `{{len .Collection.items}}`, Doc: "a list's length", Group: "iteration"},
	// formatting
	"toJSON":        {Usage: `{{toJSON .Collection.pet}}`, Doc: "any value as JSON", Group: "format"},
	"toString":      {Usage: `{{toString .Body.n}}`, Doc: "any value as text", Group: "format"},
	"jsonGet":       {Usage: `{{jsonGet "a.b" .Body.raw}}`, Doc: "a gjson path into a JSON string: jsonGet path json", Group: "format"},
	"numberFormat":  {Usage: `{{numberFormat 1234567.891}}`, Doc: "thousands separators, two decimals: 1,234,567.89", Group: "format"},
	"currency":      {Usage: `{{currency .Body.total "$"}}`, Doc: "symbol followed by the number with two decimals", Group: "format"},
	"dateFmt":       {Usage: `{{now | dateFmt "Jan 2, 2006"}}`, Doc: "formats a time with a Go layout: dateFmt layout time", Group: "format"},
	"dateFormat":    {Usage: `{{dateFormat "2006-01-02" now}}`, Doc: "same as dateFmt", Group: "format"},
	"durationHuman": {Usage: `{{durationHuman 90000000000}}`, Doc: "nanoseconds as 1m30s, 2h5m, ...", Group: "format"},
}

// FuncDocs returns the documentation of every template function, by group
// and then name.
func FuncDocs() []FuncDoc {
	out := make([]FuncDoc, 0, len(funcDocs))
	for name, d := range funcDocs {
		d.Name = name
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Group != out[j].Group {
			return groupRank[out[i].Group] < groupRank[out[j].Group]
		}
		return out[i].Name < out[j].Name
	})
	return out
}

var groupRank = map[string]int{"request": 0, "pipeline": 1, "generated": 2, "string": 3, "math": 4, "iteration": 5, "format": 6}

// FuncNames lists the functions a body or header template can call,
// sorted. It is built from the same func map that renders templates.
func FuncNames() []string {
	_, funcs := (&Engine{}).buildBodyTemplateContext(nil)
	names := make([]string, 0, len(funcs))
	for name := range funcs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// DataDoc describes one field of the data a template sees.
type DataDoc struct {
	Name  string `json:"name"`
	Usage string `json:"usage"`
	Doc   string `json:"doc"`
}

// dataDocs documents every TemplateData field, in reading order.
var dataDocs = []DataDoc{
	{Name: "Path", Usage: "{{.Path.id}}", Doc: "path parameters"},
	{Name: "Query", Usage: "{{.Query.page}}", Doc: "first value of each query parameter"},
	{Name: "Header", Usage: "{{.Header.authorization}}", Doc: "request headers, lower-case names"},
	{Name: "Body", Usage: "{{.Body.user.name}}", Doc: "the JSON request body as a map; for arrays use {{body \"items.0.id\"}}"},
	{Name: "RawBody", Usage: "{{.RawBody}}", Doc: "the request body as sent"},
	{Name: "Method", Usage: "{{.Method}}", Doc: "the HTTP method"},
	{Name: "URL", Usage: "{{.URL}}", Doc: "the request URL"},
	{Name: "RequestID", Usage: "{{.RequestID}}", Doc: "the request's ID, as in its trace"},
	{Name: "Script", Usage: "{{.Script.calc.total}}", Doc: "script binding results, by outputKey"},
	{Name: "Collection", Usage: "{{.Collection.pet.name}}", Doc: "collection mapping results, by outputKey; each has _status"},
	{Name: "Validation", Usage: "{{.Validation.auth._status}}", Doc: "validation rule results, by rule name: _status (pass or fail) and the rule's properties"},
	{Name: "State", Usage: "{{.State.order.state}}", Doc: "state machine binding results, by outputKey: _status, state, previousState, reason, attributes, ..."},
}

// DataDocs documents the fields of the data a template sees.
func DataDocs() []DataDoc { return dataDocs }
