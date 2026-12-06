# ADR 0010: The third-party register is current state; return layouts are generated data

Status: accepted

## Context

The map is bitemporal because evidence must show what the firm knew at a
point in time. The register of third-party arrangements could follow the same
model. An arrangement has about sixty fields, most of them judgements that a
person revises a few times a year, and the returns built from it report the
position on a reference date chosen at submission.

The UK register and incident report, and the DORA register, each fix field
names, order and permitted values. Those lists run to hundreds of values and
the regulators revise them.

## Decision

- An arrangement is a single row holding its present state. Every create and
  update writes the full detail to the hash-chained audit log, which is the
  history. A terminated arrangement is kept, not deleted.
- The provider is an entity in the map. What relies on it, and its own
  providers, are read from the map at `valid_at`, so that part of every return
  is bitemporal.
- The reference and the provider of an arrangement cannot be changed. The
  database grants the application no update on those columns.
- The permitted values of the UK templates are generated into
  `internal/regdata` from the published workbooks and checked by the
  application, not by database constraints, so a revised list needs a release
  and no migration.
- An export never blocks on missing data. It produces the file and a list of
  issues, each tied to an arrangement and a field. Only the issues that would
  fail the regulator's validation are marked blocking.
- Exports are built on request and audited. Nothing is submitted by the
  system.

## Consequences

- A register viewed at a past `valid_at` shows today's arrangements against
  the map as it was. A return for a past reference date cannot be reproduced
  from the tables alone; the audit log holds what is needed to rebuild it.
- When a regulator publishes a new template the generated lists must be
  regenerated and values already stored may stop matching. The export reports
  those as issues.
- If arrangements need point-in-time evidence later, the audit detail already
  has the shape of a history table.
