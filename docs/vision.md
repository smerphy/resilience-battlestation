# Vision

## Thesis

Firms already have maps of their important business services. Most are
maintained by hand in a GRC tool or CMDB, and they go stale between annual
reviews.

Resilience-battlestation keeps one dependency graph that is derived from real
systems wherever possible. Every node and edge records where it came from, how
confident we are in it, and who last attested to it. Regulatory artefacts are
generated views over that graph, not separately maintained documents.

## Users

| User | What they need |
|---|---|
| Operational resilience team | IBS registry, tolerances, scenario tests, self-assessment |
| Service and engineering owners | Accurate maps of their service, attestation prompts, findings to fix |
| SRE and incident managers | Blast radius during an incident, time left before tolerance breach |
| Third-party risk team | Supplier register, concentration and critical third party exposure |
| Senior managers and board | Position against tolerance, open vulnerabilities, remediation progress |
| Internal audit and supervisors | Point-in-time evidence with provenance |

## Capabilities

In build order. See [roadmap.md](roadmap.md) for phasing.

1. **IBS registry and impact tolerances.** Tolerances are structured metrics
   (duration, customers affected, transaction value), not free text.
2. **Mapping and visualisation.** Service maps and data flows with two entry
   points: customer-down (a journey and everything beneath it) and
   infrastructure-up (a component and the customers harmed if it fails).
3. **Graph analysis.** Single points of failure, recovery-time mismatches,
   key-person risk, third-party and location concentration.
4. **Discovery connectors.** Cloud APIs, Kubernetes, Terraform state,
   OpenTelemetry traces, flow logs, CMDB or service catalogue, HRIS and
   identity provider. Followed by reconciliation, drift detection and
   attestation.
5. **Scenario testing.** A library of severe but plausible scenarios,
   blast-radius simulation, test records and remediation tracking.
6. **Live incident mode.** Map an incident to affected services, run a
   tolerance clock, pre-fill regulatory notifications.
7. **Evidence outputs.** Self-assessment, board pack, DORA Register of
   Information, obligation-to-evidence traceability.

## Customer view

Impact tolerances are defined by harm to customers, firm safety and soundness,
and market integrity. The graph therefore starts at customer segments, including
vulnerable customers, and every analysis result is expressed in those terms:
which customers, how many, through which channel, for how long.

## Non-goals

- Replacing the CMDB, observability stack, or incident management tool. We
  read from them.
- A general GRC platform. Policy management, risk registers and control
  testing beyond resilience stay elsewhere.
- Business continuity plan authoring. We link to plans as evidence.

## Commercial posture

Built for a single firm first. The option to offer it to other firms stays open
through a small set of early decisions recorded in
[ADR 0002](adr/0002-tenancy.md) and
[ADR 0004](adr/0004-regulatory-layer-as-data.md).

Intellectual property ownership needs agreeing in writing before any
commercial use, if the tool is built on the firm's time or with its data.
