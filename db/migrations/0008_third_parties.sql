-- Third parties and reporting: who the firm is for regulatory returns, and
-- the register of arrangements with third-party providers.
--
-- A provider is an entity of kind third_party in the graph, so what relies
-- on it, and which providers it relies on in turn, come from the map. An
-- arrangement is the contract: what is bought, on what terms, how material
-- it is and how the firm would leave. Arrangements are not bitemporal: the
-- register is kept as it stands, and every change is in the audit log.

-- The firm as it identifies itself in returns. One row per tenant.
create table firm_profile (
  tenant_id           uuid primary key references tenant (id),
  legal_name          text not null check (btrim(legal_name) <> ''),
  -- Legal Entity Identifier, ISO 17442.
  lei                 text not null default '' check (lei = '' or lei ~ '^[A-Z0-9]{18}[0-9]{2}$'),
  -- ISO 3166-1 alpha-2.
  country             text not null default '' check (country = '' or country ~ '^[A-Z]{2}$'),
  -- The type of entity, in the firm's own words or a regulator's list.
  entity_type         text not null default '',
  competent_authority text not null default '',
  -- ISO 4217.
  reporting_currency  text not null default 'GBP' check (reporting_currency ~ '^[A-Z]{3}$'),
  total_assets        numeric check (total_assets is null or total_assets >= 0),
  -- Firm Reference Number on the Financial Services Register, and that of
  -- the group holding company where there is one.
  frn                 text not null default '' check (frn = '' or frn ~ '^[0-9]{6,7}$'),
  group_frn           text not null default '' check (group_frn = '' or group_frn ~ '^[0-9]{6,7}$'),
  updated_at          timestamptz not null default now(),
  updated_by          text not null
);

create table third_party_arrangement (
  tenant_id          uuid not null references tenant (id),
  id                 uuid primary key default gen_random_uuid(),
  -- The firm's own contract reference. Unique within the firm.
  reference          text not null check (reference ~ '^[A-Za-z0-9][A-Za-z0-9._/-]{0,63}$'),
  provider_entity_id uuid not null,
  title              text not null check (btrim(title) <> ''),
  description        text not null default '',

  arrangement_type   text not null default 'standalone'
    check (arrangement_type in ('standalone', 'overarching', 'subsequent')),
  -- The overarching arrangement a subsequent one sits under.
  overarching_reference text not null default '',
  outsourcing        boolean not null default false,
  intragroup         boolean not null default false,
  ict_service        boolean not null default false,
  -- The type of ICT service, from the list in the taxonomy (S01 to S19).
  ict_service_type   text not null default '' check (ict_service_type = '' or ict_service_type ~ '^S(0[1-9]|1[0-9])$'),

  -- Whether the firm judges the arrangement material, and why.
  material              boolean not null default false,
  materiality_rationale text not null default '',
  last_assessed         date,

  start_date            date not null,
  end_date              date,
  next_review           date,
  notice_days_firm      integer check (notice_days_firm is null or notice_days_firm >= 0),
  notice_days_provider  integer check (notice_days_provider is null or notice_days_provider >= 0),

  -- ISO 3166-1 alpha-2 codes.
  governing_law_country text not null default '' check (governing_law_country = '' or governing_law_country ~ '^[A-Z]{2}$'),
  service_countries     text[] not null default '{}',
  stores_data           boolean not null default false,
  data_countries        text[] not null default '{}',
  data_sensitivity      text not null default 'not_assessed'
    check (data_sensitivity in ('not_assessed', 'low', 'medium', 'high')),

  reliance              text not null default 'not_assessed'
    check (reliance in ('not_assessed', 'not_significant', 'low', 'material', 'full')),
  substitutability      text not null default 'not_assessed'
    check (substitutability in ('not_assessed', 'easy', 'medium', 'highly_complex', 'not_substitutable')),
  substitutability_note text not null default '',
  alternative_providers text not null default 'not_assessed'
    check (alternative_providers in ('not_assessed', 'yes', 'no')),
  alternative_provider_names text not null default '',
  reintegration         text not null default 'not_assessed'
    check (reintegration in ('not_assessed', 'easy', 'difficult', 'highly_complex', 'impossible')),
  discontinuation_impact text not null default 'not_assessed'
    check (discontinuation_impact in ('not_assessed', 'low', 'medium', 'high')),
  exit_plan             text not null default 'none'
    check (exit_plan in ('none', 'documented', 'tested')),
  exit_plan_tested_on   date,
  last_audit            date,

  annual_cost           numeric check (annual_cost is null or annual_cost >= 0),
  currency              text not null default 'GBP' check (currency ~ '^[A-Z]{3}$'),
  owner                 text not null check (btrim(owner) <> ''),

  -- The fields below follow the UK register of material third-party
  -- arrangements. The service type, function category and reasons for
  -- materiality hold values from that register's lists, checked by the
  -- application so the lists can change without a migration.
  service_type          text not null default '',
  cloud_deployment      text not null default 'non_cloud'
    check (cloud_deployment in ('non_cloud', 'public', 'private', 'hybrid')),
  service_start_date    date,
  materiality_reasons   text[] not null default '{}',
  function_category     text not null default '',
  -- Whether the provider supports a core element of the services relying on it.
  core_to_service       boolean not null default false,
  risk_assessment_date    date,
  risk_assessment_outcome text not null default 'not_done'
    check (risk_assessment_outcome in ('not_done', 'satisfactory', 'non_satisfactory', 'ongoing')),
  risk_assessment_note    text not null default '',
  audit_outcome           text not null default 'not_done'
    check (audit_outcome in ('not_done', 'satisfactory', 'non_satisfactory', 'ongoing')),
  financial_dd_date       date,
  financial_dd_outcome    text not null default 'not_done'
    check (financial_dd_outcome in ('not_done', 'satisfactory', 'non_satisfactory', 'ongoing')),
  cyber_dd_date           date,
  cyber_dd_outcome        text not null default 'not_done'
    check (cyber_dd_outcome in ('not_done', 'satisfactory', 'non_satisfactory', 'ongoing')),
  -- Whether the arrangement meets the rules that apply to it, and how the
  -- firm knows or what it is doing about a gap.
  compliant               boolean not null default false,
  compliance_note         text not null default '',
  smf_signed_off          boolean not null default false,
  governance_committee    text not null default '',
  governance_approved     date,

  status                text not null default 'active' check (status in ('active', 'terminated')),
  termination_reason    text not null default '',

  created_at            timestamptz not null default now(),
  created_by            text not null,
  updated_at            timestamptz not null default now(),
  updated_by            text not null,

  unique (tenant_id, reference),
  foreign key (tenant_id, provider_entity_id) references entity (tenant_id, id),
  check (end_date is null or end_date >= start_date),
  check ((arrangement_type = 'subsequent') = (overarching_reference <> '')),
  check (not ict_service or ict_service_type <> ''),
  check (not material or btrim(materiality_rationale) <> ''),
  check (exit_plan = 'tested' or exit_plan_tested_on is null),
  check (status <> 'terminated' or btrim(termination_reason) <> ''),
  check (array_position(service_countries, null) is null),
  check (array_position(data_countries, null) is null),
  check (array_position(materiality_reasons, null) is null),
  check ((risk_assessment_outcome = 'not_done') = (risk_assessment_date is null)),
  check ((audit_outcome = 'not_done') = (last_audit is null)),
  check ((financial_dd_outcome = 'not_done') = (financial_dd_date is null)),
  check ((cyber_dd_outcome = 'not_done') = (cyber_dd_date is null))
);

create index third_party_arrangement_provider_idx on third_party_arrangement (tenant_id, provider_entity_id);

do $$
declare
  tbl text;
begin
  foreach tbl in array array['firm_profile', 'third_party_arrangement'] loop
    execute format('alter table %I enable row level security', tbl);
    execute format('alter table %I force row level security', tbl);
    execute format(
      'create policy tenant_isolation on %I
         using (tenant_id = app.current_tenant_id())
         with check (tenant_id = app.current_tenant_id())', tbl);
  end loop;
end;
$$;

grant select, insert on firm_profile, third_party_arrangement to battlestation_app;
grant update (legal_name, lei, country, entity_type, competent_authority, reporting_currency, total_assets, frn, group_frn,
              updated_at, updated_by)
  on firm_profile to battlestation_app;
-- The reference and the provider identify the arrangement and are not changed.
grant update (title, description, arrangement_type, overarching_reference, outsourcing, intragroup,
              ict_service, ict_service_type, material, materiality_rationale, last_assessed,
              start_date, end_date, next_review, notice_days_firm, notice_days_provider,
              governing_law_country, service_countries, stores_data, data_countries, data_sensitivity,
              reliance, substitutability, substitutability_note, alternative_providers,
              alternative_provider_names, reintegration, discontinuation_impact, exit_plan,
              exit_plan_tested_on, last_audit, annual_cost, currency, owner, status, termination_reason,
              service_type, cloud_deployment, service_start_date, materiality_reasons, function_category,
              core_to_service, risk_assessment_date, risk_assessment_outcome, risk_assessment_note,
              audit_outcome, financial_dd_date, financial_dd_outcome, cyber_dd_date, cyber_dd_outcome,
              compliant, compliance_note, smf_signed_off, governance_committee, governance_approved,
              updated_at, updated_by)
  on third_party_arrangement to battlestation_app;
