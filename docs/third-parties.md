# Third parties and regulatory returns

The register of arrangements with third-party providers is read against the
map. The map says what relies on each provider. The register says what the
contract is, how material it is and how the firm would leave. Where the two
disagree, that is a gap.

## What is recorded

| Record | Where | Notes |
|---|---|---|
| Provider | An entity of kind `third_party` in the map | Its identity is in attributes: `service`, `lei`, `registration_number`, `country`, `ultimate_parent`, `ultimate_parent_lei`, `person_type`, `designated_ctp` |
| Arrangement | `third_party_arrangement` | One row per contract, identified by the firm's own reference. Linked to one provider. |
| Firm profile | `firm_profile` | Legal name, LEI, FRN, group FRN, country, type of entity, competent authority, reporting currency, total assets. One per firm. |

An arrangement is not bitemporal. The register is kept as it stands and every
change is in the audit log ([ADR 0010](adr/0010-register-as-current-state.md)).
A terminated arrangement stays on the register with a reason. The reference
and the provider cannot be changed.

Arrangements and the firm profile are maintained in the UI, through the API
or by import ([import-format.md](import-format.md)).

Which providers a provider relies on in turn comes from `depends_on`
relationships between `third_party` entities in the map, so a fourth party
appears once someone maps it.

## Gaps

`GET /v1/third-parties` returns each provider with the important business
services that rely on it, its arrangements and its gaps.

An arrangement is treated as significant when it is judged material or an
important business service relies on its provider.

| Gap | Severity | Raised when |
|---|---|---|
| `not_substitutable` | critical | A significant arrangement is assessed as not substitutable and has no exit plan |
| `unregistered_provider` | high | A business service relies on the provider directly and the register holds no active arrangement with it. Medium when the provider supplies part of the estate that no important business service relies on. |
| `no_exit_plan` | high | A significant arrangement has no exit plan |
| `contract_expired` | high | The end date has passed and the arrangement is still active |
| `supports_service_not_material` | medium | An important business service relies on the provider and the arrangement is not judged material |
| `contract_expiring` | medium | The end date is within 90 days |
| `review_overdue` | medium | The next review date has passed |
| `assessment_stale` | medium or low | A significant arrangement has never been assessed for materiality (medium), or was last assessed over a year ago (low) |
| `not_assessed` | medium | A significant arrangement has no assessment of substitutability, alternative providers, reintegration or the impact of discontinuing |
| `exit_plan_untested` | low | A significant arrangement has an exit plan that has not been tested |
| `provider_identity_missing` | low | A provider with an active arrangement has no LEI |
| `fourth_party_unregistered` | low | A business service relies on the provider only through another provider, and the firm has no arrangement with it |
| `provider_not_in_use` | low | The register holds an arrangement with a provider that nothing in the map uses |

Dates are judged at `valid_at`.

## Critical third parties

A provider is flagged by setting `designated_ctp: true` on its entity. The
flag is the firm's own record of HM Treasury's designations; nothing checks it
against a list. For each flagged provider the page shows the share of
important business services that rely on it and the firm's other providers
that rely on it too.

The CTP regime places duties on the designated provider, not on the firm. The
firm stays responsible for the risk under SS2/21 and its operational
resilience rules, so the product shows exposure and does not track CTP
obligations.

## UK register of material third-party arrangements

`POST /v1/third-parties/uk-register` builds the register in the layout of the
template published with PRA PS7/26 and FCA PS26/2: the six header fields and
46 data columns, fields 2.01 to 5.03. It applies from 18 March 2027 and is
submitted annually through RegData.

- One row per active, material arrangement, and one further row for each
  mapped provider behind it, with the rank in the chain.
- Service type, function category, reasons for materiality and country names
  are the template's own list values. `internal/regdata/uk_templates.go` is
  generated from the published workbook.
- The CSV has the template's two heading rows. Paste the data rows into the
  template's data sheet. Cells that a spreadsheet would read as a formula are
  prefixed with an apostrophe.
- `format=json` returns the same rows with a list of issues: what is missing
  or needs checking before submission.

Left for a person:

- Impact tolerances by regulatory objective (fields 3.07 to 3.12). The product
  holds one tolerance per service and metric, not one per objective.
- A notification of a new or changed material arrangement (Form M) is not
  generated.

## DORA Register of Information

`POST /v1/third-parties/dora-register` builds the register as the EBA's
plain-csv reporting package: a zip with `META-INF/reportPackage.json`,
`reports/report.json`, `parameters.csv`, `FilingIndicators.csv` and the 15
templates `b_01.01.csv` to `b_99.01.csv`, using the data point model's column
codes and enumeration codes.

- Arrangements marked as an ICT service are reported. The reference date is
  `valid_at`.
- A function is an important business service that relies on the provider, so
  functions come from the map. A provider nothing relies on is reported
  against a function named as not mapped, and the export says so.
- Recovery time and recovery point objectives of a function come from the
  objectives recorded for the service, where there are any.
- `format=json` returns the tables and the issues. An issue marked `blocking`
  would make the package fail validation, for example a firm with no LEI.

Not yet verified, so check before a real submission:

- Which taxonomy version applies for the reference date. The package declares
  the DORA 4.0 entry point.
- The mapping from the hierarchy of entity types in the ITS to the codes used
  in `B_01.02`, and the code used for a provider identified by a national
  registration number.
- Terminated arrangements are left out. The ITS expects those terminated in
  the reporting year.
- The location where data is processed is taken to be where it is stored.
- A single entity is reported. Groups, branches and intra-group chains are
  not modelled.

## What the exports do not do

Nothing is sent from this system. A person checks the file and submits it
through the regulator's own channel. Each export is recorded in the audit log
as `third_party_register.export` or `dora_register.export`, with the number of
rows and issues.

## Sources

- PRA PS7/26 and FCA PS26/2, with the register template and the reporting
  fields document (March 2026)
- PRA SS2/21 and SS1/26; FCA FG26/3 and FG26/4
- Commission Implementing Regulation (EU) 2024/2956 and its corrigendum
- EBA guidance on preparing the register of information, sample package and
  validation rules
