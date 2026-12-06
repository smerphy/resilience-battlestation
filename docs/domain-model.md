# Domain model

## Shape

```
CustomerSegment
  └─ consumes ─> BusinessService (may be designated an IBS)
       └─ delivered_by ─> Process
            └─ depends_on ─> Application
                 ├─ runs_on ─────> Compute / Network / Datastore / Facility
                 ├─ operated_by ─> Team / Role / Person
                 ├─ supplied_by ─> ThirdParty ─ supplied_by ─> ThirdParty (fourth party)
                 └─ flows_to ────> Application / Datastore / ThirdParty (data flow)
```

Everything is an **entity** with a **kind**. Kinds belong to a **pillar**.
The pillars are the PRA's five resource types plus three structural ones.

| Pillar | Example kinds |
|---|---|
| customer | customer_segment |
| business_service | business_service, channel |
| people | team, role, person |
| processes | process |
| technology | application, compute, datastore, network_device, network_segment |
| facilities | facility |
| information | data_asset |
| third_party | third_party |

Kinds and pillars are reference data, so a firm can add kinds without a schema
change.

## Relationships

A relationship is a typed, directed edge. The direction always reads "source
relies on target", so failure travels from target to source.

| Type | Meaning | Propagates failure |
|---|---|---|
| consumes | Customer segment uses a business service | yes |
| delivered_by | Business service is delivered by a process | yes |
| depends_on | Generic technical or process dependency | yes |
| runs_on | Hosted on compute, network or facility | yes |
| operated_by | Needs these people to run | yes |
| supplied_by | Provided by a third party | yes |
| flows_to | Data moves from source to target | no |
| owned_by | Accountability, not a runtime dependency | no |

Each relationship version carries the semantics that simulation depends on:

| Field | Values | Use |
|---|---|---|
| dependency_mode | hard, soft | Hard: source fails when target fails. Soft: source degrades. |
| criticality | critical, high, medium, low | Ranking findings |
| substitutability | none, manual, automatic | Whether an alternative exists and how it is invoked |
| failover_time | interval | Time to invoke the substitute |

Data-flow edges carry classification, jurisdiction and volume in `attributes`.

## Time

Entities and relationships are **bitemporal**. Each version row has two
periods.

| Period | Question it answers |
|---|---|
| valid_period | When was this true in the real world? |
| recorded_period | When did the system believe it? |

A correction never overwrites. It closes the recorded period of the old version
and inserts a new one. This supports the supervisory question "what did your
map show on a given date, and what did you know at that time".

## Provenance

| Field | Meaning |
|---|---|
| source | observed (a connector saw it), declared (a person entered it), imported (bulk load) |
| confidence | 0 to 1, set by reconciliation |
| last_observed_at | Most recent connector sighting |
| attestation | A named person confirmed a specific version, with an expiry |

Attestations attach to a version, so any change to an entity or relationship
leaves the new version unattested until someone confirms it.

Raw connector output lands in an append-only **observation** log.
Reconciliation turns observations into versions. See
[ADR 0003](adr/0003-bitemporal-graph-and-observation-log.md).

## Regulatory facts

These are first-class tables, not attributes, because they need approval
history.

| Table | Contents |
|---|---|
| important_business_service | Designation of a business service as an IBS, rationale, accountable executive, approval |
| impact_tolerance | Metric, threshold, rationale and approval for an IBS |
| recovery_objective | Target RTO and RPO for any entity, plus the demonstrated RTO from the last test |

Designations and tolerances share a lifecycle.

| Status | Meaning |
|---|---|
| proposed | Awaiting a decision. Not in force. One open proposal per service (and metric). |
| approved | In force from approval until replaced or ended |
| rejected | Declined by an approver, with a reason |
| withdrawn | Withdrawn by an editor, or replaced by a later import |

A proposal cannot be edited, only decided. Approval by the proposer is refused.
Approving a proposal ends the record it replaces at the same instant.

## Derived analysis

All of these are graph computations, not stored facts.

Analysis covers services with an approved designation. A strict path is one
made only of hard dependencies with no substitute: if anything on it fails, the
service stops. A hard dependency with a substitute is an outage for its
failover time. A soft dependency degrades the service and is not followed.

| Finding | Severity | Rule |
|---|---|---|
| Single point of failure | Medium | A technology, facility, information or third-party entity on a strict path |
| Key-person dependency | High | A person, or a team with a headcount of two or fewer, on a strict path |
| Recovery slower than tolerance | Critical if tested, else high | An entity on a strict path whose demonstrated recovery time, or else its objective, exceeds the service's maximum tolerable duration |
| Failover slower than tolerance | High | A hard dependency with a substitute whose failover time exceeds the maximum tolerable duration |
| Recovery objective missed in test | Medium | Demonstrated time exceeds the objective but is within tolerance |
| No recovery objective | Low | An application, datastore or third party on a strict path has none recorded |
| Concentration | High or medium | Two or more designated services reach the same third party or facility by any path. High when three quarters or more do, or the third party is a designated critical third party |
| Map not attested | Medium | Entities supporting the service have no current attestation |

Every finding carries the path from the service to its subject and the
customer segments that use the affected services.

Not yet covered: freshness limits per kind and capacity (a substitute that
cannot carry the load). Common-mode failure of a substitute is found by
simulating a scenario, below.

## Scenario testing

A scenario is a named set of entities that fail together, with an optional
assumed outage. It is stored once and versioned by a revision number.
Simulating it is a graph computation at a point in time:

1. Each failed entity is down for the scenario's assumed outage, or else its
   demonstrated recovery time, or else its recovery objective. With none of
   these the downtime is unknown.
2. Failure propagates up relationships that propagate failure. A hard
   dependency with no substitute passes the downtime on in full.
3. Relationships of one type from one source that each have a substitute are
   alternatives to one another. If some survive, the source is down for the
   failover time. If all fail together, it is down until the first recovers.
   A lone relationship with a substitute stands for an alternative that is not
   in the map, which is assumed to survive.
4. A soft dependency, or a service reached only through one, is degraded.

| Outcome | Meaning |
|---|---|
| Breaches tolerance | Disruption exceeds the approved maximum tolerable duration |
| Cannot be determined | A downtime on the path is unknown, or no tolerance is approved |
| Within tolerance | Disrupted, for no longer than the tolerance |
| Degraded | Reached only through soft dependencies |
| Unaffected | Nothing the service depends on fails |

Every outcome carries the path to the failed entity and notes on each
assumption used, such as an untested recovery objective.

A scenario test is an immutable record: the scenario as it stood, the point in
time of the map, the outcome per service, who ran it and how (simulation,
desktop exercise or live test). An exercise or live test must say what it
found.

A remediation action is raised against a vulnerability, a scenario test or an
incident. It
has an owner, a due date and a status: open, in progress, done or risk
accepted. Accepting a risk needs a reason and an approver other than the
person who raised the action.

## Incidents

An incident records what is failing, confirmed periods of disruption or
degradation per business service, a timeline, the regulatory reporting
decision and notification drafts. The tolerance clock of a service is the
total of its confirmed disrupted periods against the approved maximum
tolerable duration. The map's prediction for unconfirmed services is shown
beside it. See [incidents.md](incidents.md) and
[ADR 0009](adr/0009-people-confirm-service-disruption.md).

An incident is open, then resolved, then closed. Resolution stores the
tolerance position. Closing records the root cause and lessons learned and is
final. Remediation actions can be raised against an incident.

## Planned, not yet in the schema

Obligations and evidence links, report templates as data, the third-party
register.
