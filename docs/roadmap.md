# Roadmap

Phases are ordered by dependency. Durations are not estimated yet.

| Phase | Outcome | Scope |
|---|---|---|
| 0. Foundations (done) | A graph that can be loaded and queried at a point in time | Schema, Go service skeleton, auth, synthetic bank dataset, CSV and YAML import |
| 1. Registry and maps | Resilience team can maintain IBS, tolerances and maps in the tool | IBS registry, tolerance approval, service map and data-flow views, attestation workflow |
| 2. Analysis and evidence | First regulatory output generated from the graph | Single points of failure, recovery-time mismatch, concentration, self-assessment export |
| 3. Discovery | Maps stay current without manual upkeep | Two connectors first (cloud provider, service catalogue or CMDB), reconciliation, drift alerts |
| 4. Scenario testing | Severe but plausible scenarios run and recorded | Scenario library, simulation, test records, findings and remediation |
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

## Carried forward from phase 0

| Gap | Needed by |
|---|---|
| Authorisation: any authenticated caller reads the whole graph | Phase 1, before real data is loaded |
| Tenant is fixed per server from configuration | When a second firm is hosted on one instance |
| Import cannot retire records or correct history | Phase 1 |
| Projection is rebuilt from the database on every request | Phase 2, when analysis runs repeatedly |
| Import writes row by row | Phase 3, for connector-scale volumes |
| Migration checksums | First production install |
| No web UI | Phase 1 |
