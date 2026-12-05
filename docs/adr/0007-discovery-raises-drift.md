# ADR 0007: Discovery raises drift for review instead of writing to the map

Status: accepted

## Context

The map is regulatory evidence. People attest to it, and the analysis and the
self-assessment are generated from it. Source systems disagree with each other
and with people, they go wrong, and they cannot see how strong a dependency
is. A connector that wrote straight to the map could rename a curated record,
remove a dependency because an API call failed, or flood the analysis.

## Decision

- Connectors only read. They return a complete snapshot.
- Reconciliation compares the snapshot with the map and records each
  difference as a drift item. Applying an item is a separate, audited step.
- A connector has a mode. In `review`, a person applies every item. In `auto`,
  additions and changes to records the connector itself created are applied
  without review.
- Matching a discovered entity to an existing record, and retiring anything,
  always need a person.
- A record a person declared is never changed by a connector, linked or not.
- An observed relationship is recorded as hard with no substitute, at lower
  confidence. An existing relationship is never overwritten.
- Connectors are configured by an operator from a file, not through the API.
- Credentials are referenced, not stored: an environment variable or a mounted
  file for tokens, the workload's role for AWS.

## Consequences

- The map never changes without a person or an explicit policy behind it, and
  every change traces to a drift item and an audit entry.
- Review is work. A new connector on a large estate opens many items at once.
  Bulk actions are not built yet.
- Observed relationships read as single points of failure until someone
  records their real strength, which today means an import.
- Relationships between entities from different connectors are not discovered.
- `auto` mode trusts the source for additions. It suits an authoritative
  inventory, not a catalogue people edit freely.
