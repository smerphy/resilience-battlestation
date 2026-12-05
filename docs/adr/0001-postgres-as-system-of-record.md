# ADR 0001: PostgreSQL as the system of record

Status: accepted

## Context

The core data structure is a graph. A dedicated graph database is the obvious
candidate. The system also needs bitemporal history, row-level tenant
isolation, strong constraints, and simple backup and restore for self-hosted
installs.

## Decision

Store the graph in PostgreSQL as entity and relationship tables. Run heavy
analysis on an in-memory projection in the Go service. Use recursive queries
for simple traversals.

## Reasons

- Expected size is 10^5 to 10^6 nodes per firm, which does not need a graph
  engine.
- Range types and exclusion constraints enforce bitemporal integrity in the
  database.
- Row-level security gives tenant isolation without application trust.
- One datastore to operate, back up and get through a security review.

## Consequences

- Deep ad hoc traversals in SQL are awkward. The analysis engine covers these.
- If projection load time becomes a problem, add incremental projection or
  revisit a graph store behind the same interface.
