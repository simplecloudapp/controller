# HTTP contract quirks kept on purpose

The integration contract tests in `internal/web` pin the exact behavior of four
endpoints: status, `Content-Type`, `X-Cache`, and the JSON body or public error
object for every case.

| Endpoint | Expectation function |
|---|---|
| `PATCH /v0/server-groups` | `patchServerGroupContractExpectation` |
| `PATCH /v0/persistent-servers` | `patchPersistentServerContractExpectation` |
| `PATCH /v0/servers` | `patchServerContractExpectation` |
| `GET /v0/metrics/query_range` | `metricsQueryRangeContractExpectation` |

`expectedRouteContract` in `internal/web/route_contract_test.go` separately pins
every registered route: timeout group, method, path, handler, operation,
permission, and resource-ID resolver.

## Surprising behavior the tests pin

The following behaviors are surprising, but neither the OpenAPI annotations nor
the domain models define a conflicting rule. Changing them is therefore a
separate compatibility decision:

- Negative server-group and persistent-server priorities are accepted.
- Omitted and JSON `null` PATCH fields generally preserve existing values.
  Empty tags clear tags; empty properties preserve properties; a property value
  of `null` overwrites that property. Empty workflow objects produce nil lists,
  while explicit empty lists remain empty.
- Empty image strings are accepted. A null image preserves the persistent
  server image. Null or empty source objects preserve the existing source.
  A null server-group blueprint preserves its existing blueprint, while a null
  persistent-server blueprint is rejected because that path requires an ID.
- A null persistent-server `serverhost_id` preserves the assigned host. Empty
  IDs are invalid. Foreign-network resources and hosts are reported as 404 to
  avoid disclosing their existence.
- PATCH server player-count writes update the dedicated cache value, but the
  response is built from the earlier complete metrics entry and can therefore
  show the previous count. The promoted test states both observations.
- Malformed stored properties produce a deliberate 400 during merge and a
  deliberate 500 during response conversion.
- Equal and reversed metric ranges reach the backend and surface as 500.
  Explicit zero and negative steps are forwarded. CSV whitespace is trimmed,
  casing is normalized where documented by the handler, and duplicates are
  retained in backend parameters.
- A metric cache hit bypasses the backend and returns `X-Cache: HIT`; a miss
  returns `MISS`; cache-write failure does not fail the successful response.
- A malformed network ID currently surfaces as an authentication error whose
  public message includes the UUID parser detail.
