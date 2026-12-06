# Roadmap

Phases are ordered by dependency. Durations are not estimated yet.

| Phase | Outcome | Scope |
|---|---|---|
| 0. Foundations (done) | A graph that can be loaded and queried at a point in time | Schema, Go service skeleton, auth, synthetic bank dataset, CSV and YAML import |
| 1. Registry and maps (done) | Resilience team can maintain IBS, tolerances and maps in the tool | IBS registry, tolerance approval, service map and data-flow views, attestation workflow |
| 2. Analysis and evidence (done) | First regulatory output generated from the graph | Single points of failure, recovery-time mismatch, concentration, self-assessment export |
| 3. Discovery (done) | Maps stay current without manual upkeep | Two connectors first (cloud provider, service catalogue or CMDB), reconciliation, drift alerts |
| 4. Scenario testing (done) | Severe but plausible scenarios run and recorded | Scenario library, simulation, test records, findings and remediation |
| 5. Live incidents (done) | Tolerance position visible during an incident | Incident tool integration, tolerance clock, notification drafts |
| 6. Third parties and reporting (done) | Third-party and cross-border reporting covered | Supplier register, CTP exposure, DORA Register of Information, incident reports |

Phases 0 to 2 are the minimum useful product.

## Risks

| Risk | Mitigation |
|---|---|
| Scope spreads into CMDB, GRC and observability | Hold to the non-goals in [vision.md](vision.md). Read from those systems. |
| People and process data cannot be discovered automatically | Invest in attestation workflow early. Pull org structure from HRIS. |
| Simulation results are not trusted | Model dependency mode, substitutability and failover time from the start. Show the path behind every finding. |
| Maps go stale anyway | Freshness limits per kind, attestation expiry, drift alerts to owners |
| The tool itself becomes a single point of failure or a target | Security baseline in [architecture.md](architecture.md). Map the tool in its own graph. |
| Reporting rules change | Regulatory content is versioned data, see [ADR 0004](adr/0004-regulatory-layer-as-data.md) |

## Open questions

1. Whether the firm reports incidents to the FCA as standard or enhanced, and which DORA taxonomy version applies to the first Register of Information it must file.
2. Which source systems hold the best existing dependency data at the first
   firm.
3. Intellectual property ownership if the tool is later offered to other firms.

## Carried forward

| Gap | Needed by |
|---|---|
| Web sign-in with OIDC is untested against a real identity provider | Before first deployment |
| Authorisation is by role only; every viewer sees the whole graph | When access must be scoped by service or team |
| Anyone with the editor role can attest to anything; ownership is not checked | Before the first export goes to a board |
| Attestation history is not carried onto the historical copy made when a record changes | Before the first export goes to a board |
| The map is edited by import and discovery only. The strength of a discovered relationship can be corrected only by import. | Before discovery is used at scale |
| A data flow names its data asset in free text, not by reference to the entity | When data flows feed a return |
| Tenant is fixed per server from configuration | When a second firm is hosted on one instance |
| Import cannot retire records or correct history | Before first deployment |
| Projection is rebuilt from the database on every request, including each analysis run; the UI loads the whole graph | When the graph outgrows a few thousand entities |
| The posture board viewed in the past lists an incident that was open then but has since been resolved without its clock, because the position at that moment is not stored | Before the first export goes to a board |
| The posture board is recomputed in full on each navigation and every minute | When the graph outgrows a few thousand entities |
| Common-mode failure of alternatives is caught by simulating a scenario, not by the vulnerability rules. Capacity of a substitute is not modelled | When capacity data has a source |
| The self-assessment draft omits communications plans, the testing plan and the third-party position | Before the first export goes to a board |
| Exports are regenerated on demand; the generated document is not stored or hashed | Before the first export goes to a board |
| Regulatory facts are read at valid time only, so a past export shows later corrections to designations | Before the first export goes to a board |
| Import writes row by row; reconciliation writes accepted items one at a time | When a source exceeds tens of thousands of resources |
| The AWS Config connector is tested against a fake client, not a live account | Before first deployment |
| The Backstage connector is tested against a fake catalogue, not a live instance | Before first deployment |
| Drift is reviewed one item at a time; there is no bulk accept or dismiss | Before a connector is pointed at a large estate |
| Relationships between entities from different connectors are not discovered | As sources are prioritised |
| Drift alerts go to one webhook, not to the owner of the affected record | When ownership scoping lands |
| The observation log is not partitioned and has no retention policy | Before the first high-volume connector |
| No Kubernetes, CMDB, identity provider or HR connector | As sources are prioritised |
| Entity freshness limits per kind are stored but not yet reported | Before discovery is used at scale |
| A desktop exercise or live test records its findings as notes; observed outcomes per service are not structured, so the recorded status is the map's prediction | When exercises are run through the incident workflow |
| Simulation assumes a substitute that is not in the map survives the scenario, and says so in the outcome | When substitutes are mapped as entities |
| Simulation judges only the maximum tolerable duration, not volume or value tolerances | When those tolerances have data behind them |
| A remediation action raised against a vulnerability refers to it by finding id; if the map changes so the finding disappears, the action remains without a live subject | Before the first export goes to a board |
| Remediation history is in the audit log only; a past view lists actions with their present status | Before the first export goes to a board |
| Scenarios are not approved by a second person before they are tested | When the scenario library is owned by a committee |
| Nothing alerts when a tolerance clock passes a threshold or a reporting deadline nears; the position is seen only by looking | Before first live use |
| The incident report form covers the 43 fields of the main form. The FCA's shorter standard report and the conditions for payment service providers are not produced | Before 18 March 2027 |
| Reporting deadlines ignore public holidays and the 4-hour deadline for payment service providers | Before 18 March 2027 |
| The PagerDuty webhook is tested against hand-built payloads, not a live subscription | Before first deployment |
| Webhook endpoints have no rate limit or replay window beyond event ids | Before first deployment |
| An incident's observed recovery time does not update an entity's demonstrated recovery time | When exercises are run through the incident workflow |
| The tolerance clock judges duration only, and uses the tolerance in force now, not at each moment of the incident | When volume or value tolerances have data behind them |
| Incidents are not bitemporal; a past view lists them with their present state | Before the first export goes to a board |
| Impact tolerances are held per service and metric, not per regulatory objective, so fields 3.07 to 3.12 of the UK register are left for a person | Before 18 March 2027 |
| Arrangements are current state, not bitemporal; a return for a past date is rebuilt from the audit log by hand | Before the second annual return |
| The DORA export is unverified against the EBA's validation rules for the applicable taxonomy version, reports a single entity, omits arrangements terminated in the year, and takes the data processing location to be the storage location | Before a DORA register is filed |
| Functions in the DORA export are derived per provider from the map, not recorded per arrangement | Before a DORA register is filed |
| The notification of a new or changed material arrangement (Form M) is not generated | Before 18 March 2027 |
| The critical third party flag is set by hand on the provider; nothing checks it against HM Treasury's designations | When designations change often |
| Template lists in `internal/regdata` are generated by hand from the published workbooks; the generator is not in the repository | When a regulator next revises a template |
| Migration checksums | First production install |
| No CI workflow | Before a second contributor |
