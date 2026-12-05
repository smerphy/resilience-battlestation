# Roadmap

Phases are ordered by dependency. Durations are not estimated yet.

| Phase | Outcome | Scope |
|---|---|---|
| 0. Foundations (done) | A graph that can be loaded and queried at a point in time | Schema, Go service skeleton, auth, synthetic bank dataset, CSV and YAML import |
| 1. Registry and maps (done) | Resilience team can maintain IBS, tolerances and maps in the tool | IBS registry, tolerance approval, service map and data-flow views, attestation workflow |
| 2. Analysis and evidence (done) | First regulatory output generated from the graph | Single points of failure, recovery-time mismatch, concentration, self-assessment export |
| 3. Discovery (done) | Maps stay current without manual upkeep | Two connectors first (cloud provider, service catalogue or CMDB), reconciliation, drift alerts |
| 4. Scenario testing (done) | Severe but plausible scenarios run and recorded | Scenario library, simulation, test records, findings and remediation |
| 5. Live incidents | Tolerance position visible during an incident | Incident tool integration, tolerance clock, notification drafts |
| 6. Third parties and reporting | Third-party and cross-border reporting covered | Supplier register, CTP exposure, DORA Register of Information, incident reports |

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

1. Final rules and effective dates for UK incident and third-party reporting.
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
| A data flow names its data asset in free text, not by reference to the entity | Phase 6 |
| Tenant is fixed per server from configuration | When a second firm is hosted on one instance |
| Import cannot retire records or correct history | Before first deployment |
| Projection is rebuilt from the database on every request, including each analysis run; the UI loads the whole graph | When the graph outgrows a few thousand entities |
| Common-mode failure of alternatives is caught by simulating a scenario, not by the vulnerability rules. Capacity of a substitute is not modelled | When capacity data has a source |
| The self-assessment draft omits lessons learned from incidents and communications plans | Phase 5 |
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
| Entity freshness limits per kind are stored but not yet reported | Phase 5 |
| A desktop exercise or live test records its findings as notes; observed outcomes per service are not structured, so the recorded status is the map's prediction | Phase 5, when incidents supply observed disruption |
| Simulation assumes a substitute that is not in the map survives the scenario, and says so in the outcome | When substitutes are mapped as entities |
| Simulation judges only the maximum tolerable duration, not volume or value tolerances | When those tolerances have data behind them |
| A remediation action raised against a vulnerability refers to it by finding id; if the map changes so the finding disappears, the action remains without a live subject | Before the first export goes to a board |
| Remediation history is in the audit log only; a past view lists actions with their present status | Before the first export goes to a board |
| Scenarios are not approved by a second person before they are tested | When the scenario library is owned by a committee |
| Migration checksums | First production install |
| No CI workflow | Before a second contributor |
