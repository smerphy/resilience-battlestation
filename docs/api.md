# HTTP API

Read-only in phase 0. All `/v1` routes need `Authorization: Bearer <token>`.
The server serves one tenant, set by `BATTLESTATION_TENANT_ID`. Any
authenticated caller can read the whole graph; finer-grained authorisation is
not built yet.

## Point in time

Graph routes accept two optional RFC 3339 query parameters.

| Parameter | Meaning | Default |
|---|---|---|
| `valid_at` | The moment in the real world being asked about | now |
| `known_at` | Answer using only what the system had recorded by this moment | now |

Responses echo both values.

## Routes

| Route | Returns |
|---|---|
| `GET /healthz` | Process liveness. No authentication. |
| `GET /readyz` | Database reachability. No authentication. |
| `GET /v1/graph` | Every entity and relationship |
| `GET /v1/entities?kind=` | Entities, optionally of one kind |
| `GET /v1/entities/{id}` | One entity |
| `GET /v1/entities/{id}/dependencies?kind=&max_depth=` | Everything the entity relies on, transitively |
| `GET /v1/entities/{id}/dependents?kind=&max_depth=` | Everything that relies on the entity, transitively |
| `GET /v1/important-business-services` | Designated services with impact tolerances. Accepts `valid_at` only. |

Traversals follow only relationship types that propagate failure, so ownership
and data-flow edges are ignored. Each result has:

| Field | Meaning |
|---|---|
| `depth` | Length of the shortest path |
| `hard_path` | True when some path uses only hard dependencies |

`max_depth` is between 1 and 64. Omitted means unlimited.

## Examples

Which customers are harmed if a component fails:

```sh
curl -H "Authorization: Bearer $TOKEN" \
  "localhost:8080/v1/entities/$ID/dependents?kind=customer_segment"
```

What a service looked like on a past date, as recorded at the time:

```sh
curl -H "Authorization: Bearer $TOKEN" \
  "localhost:8080/v1/entities/$ID/dependencies?valid_at=2026-03-31T00:00:00Z&known_at=2026-03-31T00:00:00Z"
```

## Errors

Errors are JSON: `{"error": "message"}`.

| Status | Cause |
|---|---|
| 400 | Malformed timestamp, entity ID or `max_depth` |
| 401 | Missing or invalid token |
| 404 | Entity does not exist at that point in time |
| 500 | Server fault; detail is in the server log only |
