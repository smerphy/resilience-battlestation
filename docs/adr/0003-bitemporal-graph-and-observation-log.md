# ADR 0003: Bitemporal graph fed by an append-only observation log

Status: accepted

## Context

Supervisors and auditors ask what the map showed at a past date and what the
firm knew then. Discovery connectors disagree with each other and with people.
Reconciliation rules will change.

## Decision

- Entities and relationships have stable identity rows and immutable version
  rows.
- Each version has a valid period and a recorded period. Corrections close the
  recorded period and insert a new version.
- The database enforces that current versions of the same thing do not overlap
  in valid time, and that superseded versions cannot change.
- Connectors write only to an append-only observation log. A reconciler turns
  observations into versions.

## Reasons

- Point-in-time evidence is reproducible.
- Reconciliation can be replayed when rules improve.
- Every graph fact traces back to an observation or a named person.

## Consequences

- Writes are more involved than a simple update. A small repository layer hides
  this.
- The observation log grows without bound. Partitioning by month and a
  retention policy are needed before the first high-volume connector.
- Attestations attach to versions, so any change needs confirming again.
