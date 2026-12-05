-- Scenario testing: a library of severe but plausible scenarios, immutable
-- records of each test, and remediation actions for what tests and analysis
-- find.

create type scenario_category as enum (
  'technology_failure', 'third_party_failure', 'cyber_attack',
  'loss_of_premises', 'loss_of_people', 'data_corruption', 'other'
);

create table scenario (
  tenant_id      uuid not null references tenant (id),
  id             uuid primary key default gen_random_uuid(),
  name           text not null check (btrim(name) <> ''),
  category       scenario_category not null,
  description    text not null default '',
  -- The entities that fail together. Checked against the graph on save; a
  -- test records which of them existed at the time.
  entity_ids     uuid[] not null check (cardinality(entity_ids) between 1 and 200),
  -- How long the failed entities stay down. Null uses each one's recovery time.
  assumed_outage interval check (assumed_outage > interval '0'),
  -- Counts changes to what the scenario means, so a test can say which
  -- definition it ran.
  revision       integer not null default 1 check (revision >= 1),
  created_at     timestamptz not null default now(),
  created_by     text not null,
  updated_at     timestamptz not null default now(),
  updated_by     text not null,
  archived_at    timestamptz,
  unique (tenant_id, id),
  unique (tenant_id, name)
);

create type scenario_test_type as enum ('simulation', 'desktop_exercise', 'live_test');

create table scenario_test (
  tenant_id         uuid not null,
  id                uuid primary key default gen_random_uuid(),
  scenario_id       uuid not null,
  scenario_revision integer not null,
  -- The scenario as it was when tested, with the names of what failed.
  scenario          jsonb not null check (jsonb_typeof(scenario) = 'object'),
  test_type         scenario_test_type not null,
  -- The point in time of the map the test ran against.
  valid_at          timestamptz not null,
  performed_at      timestamptz not null default now(),
  performed_by      text not null,
  notes             text not null default '',
  evidence_uri      text,
  -- Outcome per important business service.
  result            jsonb not null check (jsonb_typeof(result) = 'object'),
  worst_status      text not null check (worst_status in
                      ('breach', 'undetermined', 'within_tolerance', 'degraded', 'unaffected')),
  unique (tenant_id, id),
  foreign key (tenant_id, scenario_id) references scenario (tenant_id, id)
);

create index scenario_test_latest_idx on scenario_test (tenant_id, scenario_id, performed_at desc);

-- A test record is evidence: it never changes.
create trigger scenario_test_append_only
  before update or delete on scenario_test
  for each row execute function app.reject_mutation();

create type remediation_subject as enum ('vulnerability', 'scenario_test');
create type remediation_status as enum ('open', 'in_progress', 'done', 'risk_accepted');

create table remediation_action (
  tenant_id     uuid not null references tenant (id),
  id            uuid primary key default gen_random_uuid(),
  subject_type  remediation_subject not null,
  -- A vulnerability's finding id, or a scenario test's id.
  subject_ref   text not null check (btrim(subject_ref) <> ''),
  -- What the subject was called when the action was raised.
  subject_title text not null,
  -- The business service concerned, for an action raised from a test.
  service_id    uuid,
  title         text not null check (btrim(title) <> ''),
  description   text not null default '',
  owner         text not null check (btrim(owner) <> ''),
  due_date      date not null,
  status        remediation_status not null default 'open',
  -- Why the status is what it is. Required to accept a risk.
  status_note   text not null default '',
  created_at    timestamptz not null default now(),
  created_by    text not null,
  updated_at    timestamptz not null default now(),
  updated_by    text not null,
  closed_at     timestamptz,
  unique (tenant_id, id),
  foreign key (tenant_id, service_id) references entity (tenant_id, id),
  check ((status in ('done', 'risk_accepted')) = (closed_at is not null)),
  check (status <> 'risk_accepted' or btrim(status_note) <> '')
);

create index remediation_action_subject_idx on remediation_action (tenant_id, subject_type, subject_ref);

do $$
declare
  tbl text;
begin
  foreach tbl in array array['scenario', 'scenario_test', 'remediation_action'] loop
    execute format('alter table %I enable row level security', tbl);
    execute format('alter table %I force row level security', tbl);
    execute format(
      'create policy tenant_isolation on %I
         using (tenant_id = app.current_tenant_id())
         with check (tenant_id = app.current_tenant_id())', tbl);
  end loop;
end;
$$;

grant select, insert on scenario, scenario_test, remediation_action to battlestation_app;
grant update (name, category, description, entity_ids, assumed_outage, revision, updated_at, updated_by, archived_at)
  on scenario to battlestation_app;
grant update (title, description, owner, due_date, status, status_note, updated_at, updated_by, closed_at)
  on remediation_action to battlestation_app;
