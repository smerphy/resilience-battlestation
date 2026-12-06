# ADR 0009: People confirm service disruption; the map only predicts it

Status: accepted

## Context

An impact tolerance is measured in actual disruption to a business service.
Incident tools report component alerts, not whether customers can be served.
The map can say which services rely on a failing component, but a substitute
may have worked, or the alert may be wrong. A tolerance clock that starts on
an alert would cry breach on false alarms. One that waits for confirmation
could hide a breach while people are busy.

## Decision

- An incident records what is failing and, separately, confirmed periods of
  impact per business service. Only a person records impact.
- The tolerance clock counts confirmed disrupted time, summed across periods
  within the incident. Degradation does not run it.
- Until a service is confirmed, the map's prediction is shown beside the
  confirmed clocks, timed from the start of the incident. It is labelled as a
  prediction and never counted as a breach in evidence.
- Incident tools open incidents and add to the timeline through signed
  webhooks. They never start, stop or resolve anything.
- Resolution stores the tolerance position. Evidence reads the stored
  position, not a recomputation.
- The timeline and notification drafts are append-only. The system drafts
  notifications and never sends them.
- Webhook secrets and endpoints are per server, because a server serves one
  tenant ([ADR 0002](0002-tenancy.md)).

## Consequences

- Every breach in the self-assessment rests on a time a named person entered.
- The position during an incident is only as good as the times entered. A
  late confirmation can be backdated, and the timeline shows who entered it
  and when.
- An incident nobody confirms shows no breach in evidence, however long it
  ran. The prediction is still visible on the incident.
- Hosting a second tenant on one server needs per-tenant webhook endpoints.
