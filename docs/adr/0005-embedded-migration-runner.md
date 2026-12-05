# ADR 0005: Embedded forward-only migration runner

Status: accepted

## Context

Migrations were plain SQL with the tool undecided between goose and Atlas.
The files contain function bodies and `do` blocks, and self-hosted installs
benefit from a single binary with no extra tooling.

## Decision

Embed the SQL files in the binary and apply them with a small runner:
`battlestation migrate`.

- Files are named `NNNN_name.sql` and applied in order, once.
- Each file runs in one transaction together with its `schema_migration` row.
- An advisory lock serialises concurrent runs.
- Files carry no transaction control, so `psql --single-transaction` also
  works.
- There are no down migrations. A mistake is fixed by a new migration.

## Consequences

- No dependency on an external migration tool.
- No drift detection or checksums. If a migration that has been applied is
  edited, nothing notices. Add checksums before the first production install.
- Statements that cannot run in a transaction, such as
  `create index concurrently`, need runner support when first required.
