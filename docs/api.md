# HTTP API

All `/v1` routes need `Authorization: Bearer <token>` and a role. The server
serves one tenant, set by `BATTLESTATION_TENANT_ID`.

| Role | Routes |
|---|---|
| any authenticated caller | `GET /v1/me` |
| viewer (implied by any role) | Every other `GET` |
| editor | Propose, withdraw, attest |
| approver | Approve, reject, end |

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
| `GET /v1/entities/{id}/map` | The entity, everything that relies on it and everything it relies on, with all relationships between them |
| `GET /v1/registry` | Every business service with its designation, tolerances, open proposals and gaps. Accepts `valid_at` only. |
| `GET /v1/analysis` | Vulnerabilities for the services designated at `valid_at`, with counts by severity and type. Accepts `valid_at` only. |
| `GET /v1/posture` | The posture board: each important business service with a level and wording for tolerance, testing, mapping, vulnerabilities, remediation and incidents; what it relies on grouped by kind of resource; its findings, latest scenario tests, open actions and open incidents with their clocks. Also the business services not designated and the dependencies most services share. Accepts `valid_at` only. An incident resolved since `valid_at` is listed without a clock. |
| `POST /v1/self-assessment` | Self-assessment draft as a self-contained HTML attachment, or JSON with `format=json`. Accepts `valid_at`. Needs the viewer role. Every export is written to the audit log. |
| `GET /v1/connectors` | Discovery connectors with their latest run and count of open drift. Settings are not returned. |
| `GET /v1/drift?status=` | Drift items that are `open` (default), `accepted`, `dismissed` or `cleared`, each with the business services that rely on what it concerns. Always the present. |
| `GET /v1/taxonomy` | Entity kinds, relationship types and tolerance metrics |
| `GET /v1/me` | The caller's name and roles |
| `GET /config.json` | Sign-in settings for the web UI. No authentication. |

Entities and relationships carry `version_id` and an `attestation` with status
`current`, `expired` or `unattested`, judged at `valid_at`.

## Writes

Bodies are JSON. Unknown fields are rejected.

| Route | Role | Body |
|---|---|---|
| `POST /v1/designations` | editor | `service_id`, `rationale`, optional `accountable_executive_id` |
| `POST /v1/tolerances` | editor | `service_id`, `metric`, `threshold` (in the metric's unit), `rationale` |
| `POST /v1/{designations,tolerances}/{id}/approve` | approver | optional `note` |
| `POST /v1/{designations,tolerances}/{id}/reject` | approver | `note` (required) |
| `POST /v1/{designations,tolerances}/{id}/withdraw` | editor | optional `note` |
| `POST /v1/{designations,tolerances}/{id}/end` | approver | optional `note` |
| `POST /v1/attestations` | editor | `items` (1 to 500 of `{type, version_id}`), optional `note`, `valid_days` (1 to 366, default 90) |

Proposals return 201 with the new `id`. Decisions return 204. Every write is
recorded in the audit log under the caller's email, or subject if the token
has no email.

Attesting fails as a whole if any item is no longer the current version.

Traversals follow only relationship types that propagate failure, so ownership
and data-flow edges are ignored. Each result has:

| Field | Meaning |
|---|---|
| `depth` | Length of the shortest path |
| `hard_path` | True when some path uses only hard dependencies |

`max_depth` is between 1 and 64. Omitted means unlimited.

### Discovery

| Route | Role | Effect |
|---|---|---|
| `POST /v1/connectors/{id}/run` | editor | Starts a run and returns `202` with the run. Follow it through `GET /v1/connectors`. `409` if one is in progress. |
| `POST /v1/drift/{id}/accept` | editor | Applies the item to the map. For a possible match send `{"entity_id": "..."}` to link an existing record or `{"create_new": true}`. Optional `note`. |
| `POST /v1/drift/{id}/dismiss` | editor | Leaves the map as it is. `note` is required. |

An item that is no longer open returns `409`. See [discovery.md](discovery.md).

### Scenario testing

| Route | Role | Effect |
|---|---|---|
| `GET /v1/scenarios` | viewer | The library, each with its failed entities and last test. `include_archived=true` adds archived scenarios. |
| `POST /v1/scenarios`, `PUT /v1/scenarios/{id}` | editor | `name`, `category`, `description`, `entity_ids` (1 to 200), optional `assumed_outage_seconds`. A change adds a revision. A duplicate name returns `409`. |
| `POST /v1/scenarios/{id}/archive` | editor | Removes it from the library. Its tests are kept. |
| `POST /v1/scenarios/{id}/simulate` | viewer | Runs the scenario against the map at `valid_at` and returns the outcome per service. Records nothing. |
| `POST /v1/scenarios/{id}/tests` | editor | Runs it against the map now and stores the result. `test_type` is `simulation` (default), `desktop_exercise` or `live_test`; the last two need `notes`. Optional `evidence_uri`. Returns `201` with `id` and `worst_status`. |
| `GET /v1/scenario-tests` | viewer | Test records performed by `valid_at`, newest first. `scenario_id` narrows to one scenario. |
| `GET /v1/scenario-tests/{id}` | viewer | One record with its scenario snapshot and result. |

Outcome statuses are `breach`, `undetermined`, `within_tolerance`, `degraded`
and `unaffected`. The rules are in [domain-model.md](domain-model.md).

### Remediation

| Route | Role | Effect |
|---|---|---|
| `GET /v1/remediations` | viewer | Actions raised by `valid_at`, open ones first by due date. `overdue` is judged at `valid_at`; status is the present one. |
| `POST /v1/remediations` | editor | `subject_type` (`vulnerability`, `scenario_test` or `incident`), `subject_ref` (finding id, test id or incident id), `title`, `owner`, `due_date` (`YYYY-MM-DD`), optional `description` and `service_id`. For a vulnerability send its title as `subject_title`; without it the finding id is stored. For a test the scenario's name is used, and for an incident its title. |
| `PATCH /v1/remediations/{id}` | editor or approver | Any of `status`, `status_note`, `owner`, `due_date`. Statuses are `open`, `in_progress`, `done`, `risk_accepted`. |

Accepting a risk needs the approver role, a `status_note`, and a caller other
than whoever raised the action. Reopening an accepted risk needs an approver.
An approver without the editor role can do those two things and nothing else.

### Incidents

Incident reads show the present. `valid_at` on the list only hides incidents
recorded later.

| Route | Role | Effect |
|---|---|---|
| `GET /v1/incidents?status=` | viewer | Incidents, open first, each with its tolerance `position`. `status` is `open`, `resolved` or `closed`. |
| `GET /v1/incidents/{id}` | viewer | The incident with what is failing, impacts, timeline, notification drafts, `position` and reporting `deadlines`. |
| `POST /v1/incidents` | editor | `title`, optional `description`, `severity` (`sev1` to `sev4`), `started_at`, `entity_ids`. Returns `201` with `id`. |
| `PATCH /v1/incidents/{id}` | editor | `title`, `description`, `severity`, optional `started_at`. |
| `POST /v1/incidents/{id}/entities` | editor | `entity_id` is recorded as failing. |
| `DELETE /v1/incidents/{id}/entities/{entity}` | editor | No longer recorded as failing. |
| `POST /v1/incidents/{id}/services/{service}/impact` | editor | `level` is `disrupted` or `degraded`; optional `at` (default now) and `note`. Moving between levels ends the earlier period at `at`. |
| `POST /v1/incidents/{id}/services/{service}/restore` | editor | Ends the impact at `at` (default now). |
| `POST /v1/incidents/{id}/notes` | editor | `text` is added to the timeline. |
| `POST /v1/incidents/{id}/reportability` | editor | `decision` is `reportable` or `not_reportable`, with a `note`. |
| `POST /v1/incidents/{id}/resolve` | editor | Optional `at`. `409` while any service is still impacted. Stores the position. |
| `POST /v1/incidents/{id}/reopen` | editor | `note`. Resolved incidents only. |
| `POST /v1/incidents/{id}/close` | editor | `root_cause` and `lessons`. Final. |
| `POST /v1/incidents/{id}/notifications` | editor | `phase` is `initial`, `intermediate` or `final`. Stores a draft and returns `201` with `id` and `content`. |
| `POST /v1/incidents/{id}/notifications/{notification}/sent` | editor | `sent_to`, optional `at`. Records that the draft was submitted elsewhere. |

| `POST /v1/incidents/{id}/report-form?phase=&format=` | editor | The regulators' report form for `initial`, `intermediate` or `final`, as `json` (default) or `csv`. Not stored. Audited. |

Each clock in `position.clocks` has `state` (`breached`, `approaching`,
`no_tolerance`, `within`, `degraded`), `confirmed`, `ongoing`,
`elapsed_seconds`, `tolerance_seconds`, `remaining_seconds` and `breach_at`.
A changed incident that is closed returns `409`.

Webhooks from incident tools are at `/hooks/incidents/pagerduty` and
`/hooks/incidents/generic`. They take a signature, not a bearer token, and
return `202` with an `outcome` of `created`, `updated`, `duplicate` or
`ignored`. See [incidents.md](incidents.md).

### Third parties

| Route | Role | Effect |
|---|---|---|
| `GET /v1/third-parties` | viewer | `summary`, `providers` (each with services, arrangements and gaps), `gaps` worst first, `ctp_exposure` and `countries`. The map is read at `valid_at`; arrangements are the present ones. |
| `GET /v1/third-parties/reference` | viewer | The permitted values: service types, function categories, reasons for materiality, ICT service types, entity types and countries. |
| `POST /v1/arrangements` | editor | `reference`, `provider_entity_id` and the arrangement's fields. Returns `201` with `id`. `409` if the reference is in use. |
| `PUT /v1/arrangements/{id}` | editor | Replaces the arrangement's fields. The reference and provider do not change. |
| `GET /v1/firm-profile` | viewer | The firm as it identifies itself in returns. `404` until one is saved. |
| `PUT /v1/firm-profile` | editor | Saves it. |
| `POST /v1/third-parties/uk-register?format=&submission=` | editor | The UK register of material third-party arrangements as `csv` (default) or `json` with issues. `submission` is the submission number in the header. Audited. |
| `POST /v1/third-parties/dora-register?format=` | editor | The DORA Register of Information as a `zip` package (default) or `json` with tables and issues. Audited. |

Field names and values are in [third-parties.md](third-parties.md) and
[import-format.md](import-format.md). Exports are `POST` because each one
writes to the audit log.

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
| 400 | Malformed timestamp, ID, `max_depth` or request body |
| 401 | Missing or invalid token |
| 403 | Missing role, or approving your own proposal |
| 404 | Entity does not exist at that point in time, or record not found |
| 409 | The request does not fit the current state, for example an open proposal already exists |
| 422 | The request can never succeed as written, for example an empty rationale |
| 500 | Server fault; detail is in the server log only |
