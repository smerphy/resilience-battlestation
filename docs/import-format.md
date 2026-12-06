# Import format

`battlestation import` loads a declarative description of part of the graph.
YAML carries everything. CSV carries entities and relationships only.

## Semantics

| Behaviour | Detail |
|---|---|
| Source | Each document names a source. Keys are unique within a source, and a relationship can only reference keys from its own source. |
| Idempotent | Importing the same document twice writes nothing the second time. |
| Change | A changed record is treated as a real-world change at import time. The earlier state keeps its history up to that moment. |
| No retirement | Records missing from the document are left as they are. Import never ends or deletes anything. |
| Atomic | A document is validated in full, then applied in one transaction. Any error writes nothing. |
| Audited | Each applied import adds an audit log entry with the actor and counts. |
| Provenance | Imported versions have source `imported` and confidence 1. |

Designations and tolerances follow the approval lifecycle:

| In the document | Effect |
|---|---|
| With `approved_by` and `approved_at` | Recorded as approved and in force, replacing the approved record in force |
| Without them | Recorded as a proposal awaiting approval. Any approved record stays in force. |

`approved_by` must not be the importing actor.

Corrections (rewriting what was true in the past) are not supported by import
yet.

## YAML

```yaml
source: my-source            # lowercase letters, digits, dot, hyphen, underscore

entities:
  - key: app-payments        # stable identifier within this source
    kind: application        # an entity_kind code
    name: Payments gateway
    description: Optional text
    attributes: {tier: 1}    # free-form

relationships:               # source relies on target
  - type: depends_on         # a relationship_type code
    source: app-payments
    target: db-ledger
    dependency_mode: hard    # hard (default) | soft
    criticality: critical    # critical | high | medium (default) | low
    substitutability: manual # none (default) | manual | automatic
    failover_time: 45m       # needs a substitutability other than none
    attributes: {}

important_business_services:
  - service: svc-payments    # must be a business_service
    rationale: Why disruption causes intolerable harm
    accountable_executive: role-coo   # optional entity key
    approved_by: Board Risk Committee # optional; set with approved_at
    approved_at: 2026-03-12T00:00:00Z

impact_tolerances:
  - service: svc-payments
    metric: max_duration     # a tolerance_metric code; threshold is in the metric's unit
    threshold: 14400
    rationale: Why this threshold
    approved_by: Board Risk Committee
    approved_at: 2026-03-12T00:00:00Z

recovery_objectives:
  - entity: app-payments
    rto: 30m                 # required
    rpo: 0s
    demonstrated_rto: 22m    # set with demonstrated_at
    demonstrated_at: 2026-09-18T10:00:00Z
    evidence_uri: https://example.invalid/dr-test
```

Durations use Go syntax: `90s`, `45m`, `6h`, `7h30m`. Unknown fields are
rejected.

Reference codes are listed in `db/migrations/0002_seed_taxonomy.sql`.

### Scenarios

```yaml
scenarios:
  - name: Loss of the London data centre
    category: loss_of_premises
    description: Fire or flood makes the London data centre unusable.
    assumed_outage: 72h
    entities: [fac-dc-london]
```

A scenario is identified by its name. `category` is one of
`technology_failure`, `third_party_failure`, `cyber_attack`,
`loss_of_premises`, `loss_of_people`, `data_corruption` or `other`.
`entities` are the keys of what fails together. `assumed_outage` is how long
they stay down; without it each entity's own recovery time is used. Changing
a scenario gives it a new revision. Tests already recorded keep the
definition they ran.

### Firm and arrangements

```yaml
firm:
  legal_name: Halden Vale Bank plc
  lei: SYNTHHALDENVALE00000
  frn: "999001"
  country: GB
  entity_type: Credit institution
  competent_authority: Prudential Regulation Authority
  reporting_currency: GBP

arrangements:
  - reference: CLD-2023-001
    provider: tp-stratus-cloud
    title: Public cloud hosting for production workloads
    owner: Head of Cloud Platform
    start_date: 2023-04-01
    end_date: 2028-03-31
    material: true
    materiality_rationale: Both production clusters run on it.
    ict_service: true
    ict_service_type: S17
    service_type: IaaS (Infrastructure)
    substitutability: highly_complex
    exit_plan: documented
```

`firm` replaces the firm profile. An arrangement is identified by its
`reference`; importing it again replaces its fields, and `provider` (the key
of a `third_party` entity) cannot change. `title`, `owner` and `start_date`
are required. The other fields are those of the API, listed with their values
in `data/synthetic-bank/bank.yaml` and checked on import:

| Field | Values |
|---|---|
| `arrangement_type` | `standalone`, `overarching`, `subsequent` (with `overarching_reference`) |
| `ict_service_type` | `S01` to `S19`, required when `ict_service` is true |
| `service_type`, `function_category`, `materiality_reasons` | The UK register's list values, from `GET /v1/third-parties/reference` |
| `cloud_deployment` | `non_cloud`, `public`, `private`, `hybrid` |
| `reliance` | `not_assessed`, `not_significant`, `low`, `material`, `full` |
| `substitutability` | `not_assessed`, `easy`, `medium`, `highly_complex`, `not_substitutable` |
| `reintegration` | `not_assessed`, `easy`, `difficult`, `highly_complex`, `impossible` |
| `discontinuation_impact`, `data_sensitivity` | `not_assessed`, `low`, `medium`, `high` |
| `exit_plan` | `none`, `documented`, `tested` (with `exit_plan_tested_on`) |
| `*_outcome` | `not_done`, `satisfactory`, `non_satisfactory`, `ongoing`; a date is required unless `not_done` |
| Countries | ISO 3166-1 alpha-2 |

A material arrangement needs a `materiality_rationale`. Arrangements are not
part of the CSV format.

## CSV

```sh
battlestation import -source my-source \
  -entities-csv entities.csv -relationships-csv relationships.csv
```

| File | Required columns | Optional columns |
|---|---|---|
| Entities | `key`, `kind`, `name` | `description` |
| Relationships | `type`, `source`, `target` | `dependency_mode`, `criticality`, `substitutability`, `failover_time` |

Any column named `attr.<name>` becomes a string attribute. Blank cells are
omitted. Other columns are rejected.

See `data/synthetic-bank/` for worked examples of both formats.
