# resilience-battlestation

Operational resilience tooling built on an evidence-backed dependency graph.
It maps customers and important business services down to the people,
processes, technology, facilities, information and third parties that deliver
them, and generates regulatory evidence from that map.

Status: phase 6 of the [roadmap](docs/roadmap.md). The graph loads from YAML or
CSV and can be queried at any point in time. A web UI opens on a posture
board, one row per important business service, and gives each service a page
of its own: what it relies on, its weak points, tests, evidence and any open
incident. It also covers designations and impact tolerances with four-eyes
approval, service maps and data flows, attestation, and vulnerabilities found
by analysing the maps. A self-assessment draft can be exported as a printable document.
Connectors for Backstage and AWS Config compare source systems with the map
and raise the differences for review.
A scenario library can be simulated against the map, each test is kept as an
immutable record, and remediation actions track what tests and analysis find.
During an incident each important business service is timed against its
impact tolerance, incidents can arrive from PagerDuty or any tool that posts a
signed webhook, and regulatory notifications are drafted from the record and
laid out as the regulators' report form.
A register of third-party arrangements is read against the map to show what
is missing, exposure to critical third parties, and the UK register of
material third-party arrangements and the DORA Register of Information as
files ready to check and submit.

## Documents

| Document | Contents |
|---|---|
| [docs/vision.md](docs/vision.md) | Thesis, users, capabilities, non-goals |
| [docs/regulatory-scope.md](docs/regulatory-scope.md) | Regimes covered and what each drives in the product |
| [docs/domain-model.md](docs/domain-model.md) | Entities, relationships, temporal model, provenance |
| [docs/architecture.md](docs/architecture.md) | Stack, components, security baseline |
| [docs/import-format.md](docs/import-format.md) | YAML and CSV import formats and semantics |
| [docs/api.md](docs/api.md) | HTTP API reference |
| [docs/discovery.md](docs/discovery.md) | Connectors, drift and how to configure them |
| [docs/incidents.md](docs/incidents.md) | Tolerance clocks, reporting deadlines and connecting an incident tool |
| [docs/third-parties.md](docs/third-parties.md) | The arrangement register, its gaps and the regulatory returns |
| [docs/roadmap.md](docs/roadmap.md) | Phased delivery plan and risks |
| [docs/ui.md](docs/ui.md) | How the web UI is organised and why |
| [docs/adr/](docs/adr/) | Architecture decision records |

## Layout

| Path | Contents |
|---|---|
| `cmd/battlestation` | CLI entry point: `migrate`, `tenant-create`, `import`, `serve` |
| `db/migrations` | Forward-only SQL migrations, embedded in the binary |
| `internal/store` | Connection pool, tenant-scoped transactions, migration runner, read queries |
| `internal/graph` | In-memory point-in-time projection and traversals |
| `internal/analysis` | Vulnerability rules run over the projection |
| `internal/simulation` | Scenario simulation over the projection |
| `internal/incident` | Tolerance clocks and notification drafts |
| `internal/report` | Self-assessment content and its printable HTML |
| `internal/discovery` | Connectors, reconciliation and drift |
| `internal/importer` | YAML and CSV loading, validation, idempotent apply |
| `internal/auth` | Bearer-token authentication and roles (OIDC, development tokens) |
| `internal/httpapi` | HTTP API |
| `internal/webui` | Serves the built web UI, embedded in the binary |
| `web` | Web UI source (React, TypeScript) |
| `data/synthetic-bank` | Fictional bank dataset for development, tests and demos |

## Quick start

Requires Go 1.25 or later, Node 22 or later and PostgreSQL 15 or later.

```sh
make build

# 1. Migrate as a role that owns the schema and has CREATEROLE.
export BATTLESTATION_DATABASE_URL=postgres://owner@localhost:5432/battlestation
bin/battlestation migrate

# 2. Create a login role for the application (once per cluster).
psql "$BATTLESTATION_DATABASE_URL" -c \
  "create role battlestation_login login password '...' in role battlestation_app"

# 3. Everything else runs as the application role.
export BATTLESTATION_DATABASE_URL=postgres://battlestation_login:...@localhost:5432/battlestation
export BATTLESTATION_TENANT_ID=$(bin/battlestation tenant-create -slug halden-vale -name "Halden Vale Bank")
bin/battlestation import data/synthetic-bank/bank.yaml

# 4. Serve with development sign-in, then open http://localhost:8080.
export BATTLESTATION_AUTH_MODE=dev-token
export BATTLESTATION_DEV_TOKEN=$(openssl rand -hex 24)           # editor and approver
export BATTLESTATION_DEV_APPROVER_TOKEN=$(openssl rand -hex 24)  # second approver
bin/battlestation serve
```

The UI asks for a development token. Approving a proposal needs a different
person from the one who made it, so sign in with the second token to approve
what the first proposed.

`make build` runs `npm ci` and builds the UI. `go build ./cmd/battlestation`
alone still works and produces an API-only binary.

## Configuration

| Variable | Used by | Meaning |
|---|---|---|
| `BATTLESTATION_DATABASE_URL` | all commands | PostgreSQL connection string (required) |
| `BATTLESTATION_TENANT_ID` | `import`, `serve` | Tenant UUID printed by `tenant-create` |
| `BATTLESTATION_LISTEN_ADDR` | `serve` | Listen address, default `:8080` |
| `BATTLESTATION_AUTH_MODE` | `serve` | `oidc` (default) or `dev-token` |
| `BATTLESTATION_OIDC_ISSUER` | `serve` | Issuer URL, required for `oidc` |
| `BATTLESTATION_OIDC_AUDIENCE` | `serve` | Expected token audience, required for `oidc` |
| `BATTLESTATION_OIDC_CLIENT_ID` | `serve` | Client ID the web UI signs in with (authorization code flow with PKCE) |
| `BATTLESTATION_OIDC_SCOPES` | `serve` | Scopes the web UI requests, default `openid profile email` |
| `BATTLESTATION_OIDC_ROLES_CLAIM` | `serve` | Token claim listing roles or groups, default `roles` |
| `BATTLESTATION_OIDC_ROLE_MAP` | `serve` | Maps claim values to roles, for example `grp-resilience=editor,grp-board=approver`. Without it the claim must contain `viewer`, `editor` or `approver`. |
| `BATTLESTATION_DEV_TOKEN` | `serve` | Shared secret of at least 32 characters, required for `dev-token`. Acts as an editor and approver. |
| `BATTLESTATION_DEV_APPROVER_TOKEN` | `serve` | Optional second development identity, an approver |
| `BATTLESTATION_DISCOVERY_SCHEDULER` | `serve` | `on` (default) runs connectors on their intervals; `off` leaves that to `discover` jobs |
| `BATTLESTATION_DRIFT_WEBHOOK_URL` | `serve`, `discover` | Optional URL told when a run finds differences to review |
| `BATTLESTATION_PAGERDUTY_WEBHOOK_SECRET` | `serve` | Signing secret of a PagerDuty webhook subscription, at least 16 characters. Unset turns the endpoint off. See [docs/incidents.md](docs/incidents.md). |
| `BATTLESTATION_INCIDENT_WEBHOOK_SECRET` | `serve` | Signing secret for the generic incident webhook, at least 16 characters. Unset turns the endpoint off. |

## Roles

| Role | Can |
|---|---|
| `viewer` | Read the graph, maps and registry |
| `editor` | Also propose and withdraw designations and tolerances, and attest |
| `approver` | Also approve, reject and end designations and tolerances |

Any role grants read access. A signed-in user with no role sees nothing. Nobody
can approve their own proposal; the database enforces this as well as the API.

`dev-token` is for local development only. Any shared environment uses `oidc`.

## Tests

```sh
make test                      # unit tests; integration tests skip
BATTLESTATION_TEST_ADMIN_URL=postgres://postgres@localhost:5432/postgres make test-integration
```

Integration tests create and drop their own databases and connect as a role
with only the application's privileges, so they also check tenant isolation
and least privilege.

`db/tests/smoke.sql` checks the schema's constraints directly:

```sh
for f in db/migrations/*.sql; do psql -d battlestation -v ON_ERROR_STOP=1 --single-transaction -f "$f"; done
psql -d battlestation -v ON_ERROR_STOP=1 -f db/tests/smoke.sql
```

## Ground rules

- No real firm data in this repository. Development, tests and demos use the
  synthetic dataset.
- Nothing firm-specific in the core. Organisation structure, service names,
  severity scales and connector endpoints come from configuration.
