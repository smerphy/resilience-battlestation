# resilience-battlestation

Operational resilience tooling built on an evidence-backed dependency graph.
It maps customers and important business services down to the people,
processes, technology, facilities, information and third parties that deliver
them, and generates regulatory evidence from that map.

Status: phase 0 of the [roadmap](docs/roadmap.md). The graph can be loaded
from YAML or CSV and queried at any point in time through an authenticated
read API. There is no web UI yet.

## Documents

| Document | Contents |
|---|---|
| [docs/vision.md](docs/vision.md) | Thesis, users, capabilities, non-goals |
| [docs/regulatory-scope.md](docs/regulatory-scope.md) | Regimes covered and what each drives in the product |
| [docs/domain-model.md](docs/domain-model.md) | Entities, relationships, temporal model, provenance |
| [docs/architecture.md](docs/architecture.md) | Stack, components, security baseline |
| [docs/import-format.md](docs/import-format.md) | YAML and CSV import formats and semantics |
| [docs/api.md](docs/api.md) | HTTP API reference |
| [docs/roadmap.md](docs/roadmap.md) | Phased delivery plan and risks |
| [docs/adr/](docs/adr/) | Architecture decision records |

## Layout

| Path | Contents |
|---|---|
| `cmd/battlestation` | CLI entry point: `migrate`, `tenant-create`, `import`, `serve` |
| `db/migrations` | Forward-only SQL migrations, embedded in the binary |
| `internal/store` | Connection pool, tenant-scoped transactions, migration runner, read queries |
| `internal/graph` | In-memory point-in-time projection and traversals |
| `internal/importer` | YAML and CSV loading, validation, idempotent apply |
| `internal/auth` | Bearer-token authentication (OIDC, development token) |
| `internal/httpapi` | Read API |
| `data/synthetic-bank` | Fictional bank dataset for development, tests and demos |

## Quick start

Requires Go 1.25 or later and PostgreSQL 15 or later.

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

# 4. Serve with a development token.
export BATTLESTATION_AUTH_MODE=dev-token
export BATTLESTATION_DEV_TOKEN=$(openssl rand -hex 24)
bin/battlestation serve &
curl -H "Authorization: Bearer $BATTLESTATION_DEV_TOKEN" \
  "localhost:8080/v1/entities?kind=business_service"
```

## Configuration

| Variable | Used by | Meaning |
|---|---|---|
| `BATTLESTATION_DATABASE_URL` | all commands | PostgreSQL connection string (required) |
| `BATTLESTATION_TENANT_ID` | `import`, `serve` | Tenant UUID printed by `tenant-create` |
| `BATTLESTATION_LISTEN_ADDR` | `serve` | Listen address, default `:8080` |
| `BATTLESTATION_AUTH_MODE` | `serve` | `oidc` (default) or `dev-token` |
| `BATTLESTATION_OIDC_ISSUER` | `serve` | Issuer URL, required for `oidc` |
| `BATTLESTATION_OIDC_AUDIENCE` | `serve` | Expected token audience, required for `oidc` |
| `BATTLESTATION_DEV_TOKEN` | `serve` | Shared secret of at least 32 characters, required for `dev-token` |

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
