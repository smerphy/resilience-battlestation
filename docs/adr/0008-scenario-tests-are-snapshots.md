# ADR 0008: A scenario test stores its result; a simulation is derived

Status: accepted

## Context

A firm must show that it tested its ability to stay within impact tolerance in
severe but plausible scenarios, and what it did about the results. The map
changes continuously. A result recomputed later would differ from what the
firm saw and acted on at the time.

## Decision

- A scenario is a set of entities that fail together. It refers to entities by
  id and is not bitemporal. A revision number counts its changes.
- Simulating is a pure computation over the projection at a point in time. It
  can be run by any viewer and stores nothing.
- Recording a test stores the scenario as it stood, the point in time of the
  map, and the full outcome per service. The record is append-only at the
  database, like the audit log.
- The simulation states its assumptions in each outcome: untested recovery
  objectives, alternatives that failed together, substitutes not in the map.
- Remediation actions are mutable working records. Their changes are in the
  audit log. Accepting a risk follows the four-eyes rule used for approvals
  ([ADR 0006](0006-decision-lifecycle.md)).
- A remediation action refers to a vulnerability by finding id, since findings
  are derived and not stored.

## Consequences

- A past test can always be shown exactly as it was, whatever the map says
  now. Re-testing after a fix is a new record, so improvement is visible.
- A wrong test record cannot be corrected, only followed by another.
- A desktop exercise or live test is recorded as the map's prediction plus
  free-text findings. Structured observed outcomes wait for incident data.
- If the map changes so a finding's id no longer occurs, its action keeps the
  title it was raised with but has no live subject.
