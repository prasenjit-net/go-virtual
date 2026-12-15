# Conditions through MCP

A condition is `{"source", "key", "operator", "value"}`; `negate: true` inverts it. All conditions in a list must match.

| source | key | example |
| --- | --- | --- |
| path | path parameter name | `{"source":"path","key":"id","operator":"eq","value":"0"}` |
| query | query parameter | `{"source":"query","key":"limit","operator":"gt","value":"100"}` |
| header | header name (case-insensitive) | `{"source":"header","key":"authorization","operator":"exists"}` |
| body | gjson path into the JSON body | `{"source":"body","key":"items.#","operator":"gte","value":"1"}` |
| script | outputKey.field of a script binding | `{"source":"script","key":"auth.ok","operator":"eq","value":"true"}` |
| validation | ruleName._status or ruleName.field | `{"source":"validation","key":"authCheck._status","operator":"eq","value":"fail"}` |
| collection | outputKey.field of a collection mapping | `{"source":"collection","key":"user._status","operator":"eq","value":"not_found"}` |
| state | outputKey.field of a state machine binding | `{"source":"state","key":"order.state","operator":"eq","value":"paid"}` |

Pipeline sources (script, validation, collection, state) only see steps at **spec or operation scope**: a response's own steps run after it is chosen. A write warns when a condition names an output key that no such step produces.

"Not equal" is `{"operator": "eq", "negate": true}`; the old `ne`, `notContains`, `notExists` are deprecated.
