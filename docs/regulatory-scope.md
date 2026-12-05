# Regulatory scope

This is a product scoping document, not legal advice. Each obligation needs
confirming against the current rule text before it is encoded in the
regulatory content pack.

## Primary: UK operational resilience

| Source | Requirement | Product feature |
|---|---|---|
| PRA SS1/21, FCA SYSC 15A (PS21/3), Bank of England FMI supervisory statements | Identify important business services | IBS registry with designation rationale and accountable executive |
| Same | Set impact tolerances for each IBS | Structured tolerance metrics with approval history |
| Same | Map people, processes, technology, facilities and information | Dependency graph with the five pillars as first-class entity kinds |
| Same | Scenario test against severe but plausible scenarios | Scenario library, simulation, test records |
| Same | Self-assessment document, approved by the board | Generated self-assessment with point-in-time evidence |
| Same | Lessons learned and remediation of vulnerabilities | Findings and remediation tracking |
| Same | Internal and external communications strategy | Out of scope initially; link as evidence |

The transition period ended on 31 March 2025. Firms must now be able to remain
within tolerance in severe but plausible scenarios, so the product focuses on
continuous evidence, not initial compliance.

## Third parties

| Source | Requirement | Product feature |
|---|---|---|
| PRA SS2/21 | Outsourcing and third-party register, materiality, exit plans, concentration risk | Third-party entities, supplier relationships, concentration analysis |
| Critical Third Parties regime (FSMA 2023, PRA SS6/24, FCA PS24/16) | Obligations fall on designated CTPs, not firms | Tag dependencies on designated CTPs and show aggregate exposure |
| PRA CP17/24, FCA CP24/28 | Operational incident reporting and structured third-party reporting | Incident report workflow and register export |

**Open item:** confirm the final incident and third-party reporting rules and
their effective dates before designing the reporting schema.

## Secondary

| Source | Relevance | Product feature |
|---|---|---|
| DORA (EU 2022/2554) | Firms with EU entities | Register of Information export, ICT incident classification |
| FCA Consumer Duty | Customer harm, vulnerable customers | Customer segment modelling, harm lens on analysis output |
| SM&CR | Individual accountability (for example SMF24) | Accountable executive on each IBS |
| CBEST, STAR-FS | Threat-led testing | Record as scenario test evidence |
| NIS Regulations 2018 and the Cyber Security and Resilience Bill | Firms outside financial services | Later content pack |
| ISO 22301, ISO 27001, NIST CSF | Control frameworks | Cross-mapping, low priority |

## How regulation is represented

Obligations, pillar taxonomy, tolerance metric types and report templates are
versioned data. See [ADR 0004](adr/0004-regulatory-layer-as-data.md).
