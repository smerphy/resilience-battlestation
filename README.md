# resilience-battlestation

Operational resilience tooling built on an evidence-backed dependency graph.
It maps customers and important business services down to the people,
processes, technology, facilities, information and third parties that deliver
them, and generates regulatory evidence from that map.

Status: planning. No application code yet.

## Documents

| Document | Contents |
|---|---|
| [docs/vision.md](docs/vision.md) | Thesis, users, capabilities, non-goals |
| [docs/regulatory-scope.md](docs/regulatory-scope.md) | Regimes covered and what each drives in the product |
| [docs/domain-model.md](docs/domain-model.md) | Entities, relationships, temporal model, provenance |
| [docs/architecture.md](docs/architecture.md) | Stack, components, security baseline |
| [docs/roadmap.md](docs/roadmap.md) | Phased delivery plan and risks |
| [docs/adr/](docs/adr/) | Architecture decision records |

## Schema

`db/migrations/` holds a first-cut PostgreSQL schema (PostgreSQL 15 or later).
`db/tests/smoke.sql` exercises tenant isolation, bitemporal constraints and the
audit chain.

```sh
createdb battlestation
psql -d battlestation -v ON_ERROR_STOP=1 -f db/migrations/0001_init.sql
psql -d battlestation -v ON_ERROR_STOP=1 -f db/migrations/0002_seed_taxonomy.sql
psql -d battlestation -v ON_ERROR_STOP=1 -f db/tests/smoke.sql
```

## Ground rules

- No real firm data in this repository. Development, tests and demos use a
  synthetic dataset.
- Nothing firm-specific in the core. Organisation structure, service names,
  severity scales and connector endpoints come from configuration.
