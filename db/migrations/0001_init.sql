-- resilience-battlestation: first-cut schema.
-- Requires PostgreSQL 15 or later (security_invoker views).
--
-- Conventions
--   * Every tenant-owned table has tenant_id, forced row-level security, and
--     composite foreign keys that include tenant_id.
--   * The application sets app.tenant_id per transaction. Unset means no rows.
--   * Entities and relationships are bitemporal: identity row plus immutable
--     version rows carrying valid_period and recorded_period.
--   * Files carry no transaction control. The migration runner (or
--     psql --single-transaction) wraps each file.
--   * A relationship reads "source relies on target".


create extension if not exists btree_gist;

create schema app;

-- ---------------------------------------------------------------------------
-- Helpers
-- ---------------------------------------------------------------------------

create function app.current_tenant_id() returns uuid
language sql stable
as $$
  select nullif(current_setting('app.tenant_id', true), '')::uuid
$$;

create function app.reject_mutation() returns trigger
language plpgsql
as $$
begin
  raise exception '% is append-only: % not permitted', tg_table_name, tg_op
    using errcode = 'restrict_violation';
end;
$$;

-- Version rows are immutable. The single permitted change is closing an open
-- recorded_period, which is how a version is superseded.
create function app.enforce_version_immutability() returns trigger
language plpgsql
as $$
begin
  if tg_op = 'DELETE' then
    raise exception '% rows cannot be deleted', tg_table_name
      using errcode = 'restrict_violation';
  end if;

  if not upper_inf(old.recorded_period) then
    raise exception '% row % is superseded and immutable', tg_table_name, old.id
      using errcode = 'restrict_violation';
  end if;

  if upper_inf(new.recorded_period)
     or lower(new.recorded_period) is distinct from lower(old.recorded_period)
     or (to_jsonb(new) - 'recorded_period') <> (to_jsonb(old) - 'recorded_period') then
    raise exception '% row % may only have its recorded_period closed', tg_table_name, old.id
      using errcode = 'restrict_violation';
  end if;

  return new;
end;
$$;

-- ---------------------------------------------------------------------------
-- Enums: semantics the analysis engine branches on
-- ---------------------------------------------------------------------------

create type provenance_source as enum ('observed', 'declared', 'imported');
create type dependency_mode   as enum ('hard', 'soft');
create type criticality       as enum ('critical', 'high', 'medium', 'low');
create type substitutability  as enum ('none', 'manual', 'automatic');
create type observation_subject as enum ('entity', 'relationship');

-- ---------------------------------------------------------------------------
-- Reference taxonomy (global, shipped as content)
-- ---------------------------------------------------------------------------

create table resource_pillar (
  code  text primary key,
  label text not null
);

create table entity_kind (
  code            text primary key,
  pillar          text not null references resource_pillar (code),
  label           text not null,
  description     text,
  -- Evidence older than this is reported as stale. Null means no limit.
  freshness_limit interval check (freshness_limit > interval '0')
);

create table relationship_type (
  code               text primary key,
  label              text not null,
  description        text,
  -- True when failure of the target can affect the source.
  propagates_failure boolean not null
);

create table tolerance_metric (
  code        text primary key,
  label       text not null,
  unit        text not null,
  description text
);

-- ---------------------------------------------------------------------------
-- Tenancy
-- ---------------------------------------------------------------------------

create table tenant (
  id         uuid primary key default gen_random_uuid(),
  slug       text not null unique check (slug ~ '^[a-z0-9][a-z0-9-]{1,62}$'),
  name       text not null,
  created_at timestamptz not null default now()
);

-- ---------------------------------------------------------------------------
-- Graph: entities
-- ---------------------------------------------------------------------------

create table entity (
  tenant_id        uuid not null references tenant (id),
  id               uuid primary key default gen_random_uuid(),
  kind             text not null references entity_kind (code),
  created_at       timestamptz not null default now(),
  last_observed_at timestamptz,
  unique (tenant_id, id)
);

create index entity_tenant_kind_idx on entity (tenant_id, kind);

create table entity_version (
  tenant_id       uuid not null,
  id              uuid primary key default gen_random_uuid(),
  entity_id       uuid not null,
  name            text not null check (btrim(name) <> ''),
  description     text,
  attributes      jsonb not null default '{}' check (jsonb_typeof(attributes) = 'object'),
  source          provenance_source not null,
  confidence      numeric(3, 2) not null default 1 check (confidence between 0 and 1),
  valid_period    tstzrange not null default tstzrange(now(), null),
  recorded_period tstzrange not null default tstzrange(now(), null),
  recorded_by     text not null,
  unique (tenant_id, id),
  foreign key (tenant_id, entity_id) references entity (tenant_id, id),
  check (not isempty(valid_period) and not lower_inf(valid_period)),
  check (not isempty(recorded_period) and not lower_inf(recorded_period)),
  -- Two versions of one entity may not both be believed for the same instant.
  exclude using gist (entity_id with =, valid_period with &&, recorded_period with &&)
);

create index entity_version_current_idx
  on entity_version (tenant_id, entity_id)
  where upper_inf(recorded_period);

create trigger entity_version_immutable
  before update or delete on entity_version
  for each row execute function app.enforce_version_immutability();

-- ---------------------------------------------------------------------------
-- Graph: relationships
-- ---------------------------------------------------------------------------

create table relationship (
  tenant_id        uuid not null references tenant (id),
  id               uuid primary key default gen_random_uuid(),
  type             text not null references relationship_type (code),
  source_entity_id uuid not null,
  target_entity_id uuid not null,
  created_at       timestamptz not null default now(),
  last_observed_at timestamptz,
  unique (tenant_id, id),
  unique (tenant_id, type, source_entity_id, target_entity_id),
  foreign key (tenant_id, source_entity_id) references entity (tenant_id, id),
  foreign key (tenant_id, target_entity_id) references entity (tenant_id, id),
  check (source_entity_id <> target_entity_id)
);

create index relationship_target_idx on relationship (tenant_id, target_entity_id);
create index relationship_source_idx on relationship (tenant_id, source_entity_id);

create table relationship_version (
  tenant_id        uuid not null,
  id               uuid primary key default gen_random_uuid(),
  relationship_id  uuid not null,
  dependency_mode  dependency_mode not null default 'hard',
  criticality      criticality not null default 'medium',
  substitutability substitutability not null default 'none',
  failover_time    interval check (failover_time >= interval '0'),
  attributes       jsonb not null default '{}' check (jsonb_typeof(attributes) = 'object'),
  source           provenance_source not null,
  confidence       numeric(3, 2) not null default 1 check (confidence between 0 and 1),
  valid_period     tstzrange not null default tstzrange(now(), null),
  recorded_period  tstzrange not null default tstzrange(now(), null),
  recorded_by      text not null,
  unique (tenant_id, id),
  foreign key (tenant_id, relationship_id) references relationship (tenant_id, id),
  check (not isempty(valid_period) and not lower_inf(valid_period)),
  check (not isempty(recorded_period) and not lower_inf(recorded_period)),
  check (failover_time is null or substitutability <> 'none'),
  exclude using gist (relationship_id with =, valid_period with &&, recorded_period with &&)
);

create index relationship_version_current_idx
  on relationship_version (tenant_id, relationship_id)
  where upper_inf(recorded_period);

create trigger relationship_version_immutable
  before update or delete on relationship_version
  for each row execute function app.enforce_version_immutability();

-- ---------------------------------------------------------------------------
-- Discovery: connectors, observations, identity resolution
-- ---------------------------------------------------------------------------

create table connector (
  tenant_id  uuid not null references tenant (id),
  id         uuid primary key default gen_random_uuid(),
  kind       text not null,
  name       text not null,
  -- Non-secret settings only. Credentials live in the secret store.
  config     jsonb not null default '{}' check (jsonb_typeof(config) = 'object'),
  secret_ref text,
  enabled    boolean not null default true,
  created_at timestamptz not null default now(),
  unique (tenant_id, id),
  unique (tenant_id, name)
);

create table observation (
  tenant_id    uuid not null,
  id           bigint generated always as identity primary key,
  connector_id uuid not null,
  subject      observation_subject not null,
  external_id  text not null,
  observed_at  timestamptz not null,
  ingested_at  timestamptz not null default now(),
  payload      jsonb not null,
  -- SHA-256 of the canonical payload, supplied by the connector runtime.
  payload_hash bytea not null check (octet_length(payload_hash) = 32),
  foreign key (tenant_id, connector_id) references connector (tenant_id, id)
);

create index observation_lookup_idx
  on observation (tenant_id, connector_id, external_id, observed_at desc);

create trigger observation_append_only
  before update or delete on observation
  for each row execute function app.reject_mutation();

create table entity_external_ref (
  tenant_id    uuid not null,
  connector_id uuid not null,
  external_id  text not null,
  entity_id    uuid not null,
  created_at   timestamptz not null default now(),
  primary key (tenant_id, connector_id, external_id),
  foreign key (tenant_id, connector_id) references connector (tenant_id, id),
  foreign key (tenant_id, entity_id) references entity (tenant_id, id)
);

create index entity_external_ref_entity_idx on entity_external_ref (tenant_id, entity_id);

-- ---------------------------------------------------------------------------
-- Attestation: a named person confirms one specific version
-- ---------------------------------------------------------------------------

create table attestation (
  tenant_id               uuid not null references tenant (id),
  id                      uuid primary key default gen_random_uuid(),
  entity_version_id       uuid,
  relationship_version_id uuid,
  attested_by             text not null,
  attested_at             timestamptz not null default now(),
  expires_at              timestamptz not null,
  note                    text,
  foreign key (tenant_id, entity_version_id) references entity_version (tenant_id, id),
  foreign key (tenant_id, relationship_version_id) references relationship_version (tenant_id, id),
  check (num_nonnulls(entity_version_id, relationship_version_id) = 1),
  check (expires_at > attested_at)
);

create index attestation_entity_version_idx
  on attestation (tenant_id, entity_version_id) where entity_version_id is not null;
create index attestation_relationship_version_idx
  on attestation (tenant_id, relationship_version_id) where relationship_version_id is not null;

create trigger attestation_append_only
  before update or delete on attestation
  for each row execute function app.reject_mutation();

-- ---------------------------------------------------------------------------
-- Regulatory facts
-- ---------------------------------------------------------------------------

-- Designation of a business service as an important business service.
create table important_business_service (
  tenant_id                       uuid not null references tenant (id),
  id                              uuid primary key default gen_random_uuid(),
  service_entity_id               uuid not null,
  rationale                       text not null check (btrim(rationale) <> ''),
  accountable_executive_entity_id uuid,
  approved_by                     text,
  approved_at                     timestamptz,
  designated_period               tstzrange not null default tstzrange(now(), null),
  created_at                      timestamptz not null default now(),
  foreign key (tenant_id, service_entity_id) references entity (tenant_id, id),
  foreign key (tenant_id, accountable_executive_entity_id) references entity (tenant_id, id),
  check (not isempty(designated_period) and not lower_inf(designated_period)),
  check ((approved_by is null) = (approved_at is null)),
  exclude using gist (service_entity_id with =, designated_period with &&)
);

-- One threshold per service and metric at a time. UK rules expect at least a
-- duration metric for each IBS; the application enforces that on approval.
create table impact_tolerance (
  tenant_id         uuid not null references tenant (id),
  id                uuid primary key default gen_random_uuid(),
  service_entity_id uuid not null,
  metric            text not null references tolerance_metric (code),
  threshold         numeric not null check (threshold > 0),
  rationale         text not null check (btrim(rationale) <> ''),
  approved_by       text,
  approved_at       timestamptz,
  valid_period      tstzrange not null default tstzrange(now(), null),
  created_at        timestamptz not null default now(),
  foreign key (tenant_id, service_entity_id) references entity (tenant_id, id),
  check (not isempty(valid_period) and not lower_inf(valid_period)),
  check ((approved_by is null) = (approved_at is null)),
  exclude using gist (service_entity_id with =, metric with =, valid_period with &&)
);

create table recovery_objective (
  tenant_id        uuid not null references tenant (id),
  id               uuid primary key default gen_random_uuid(),
  entity_id        uuid not null,
  rto              interval not null check (rto >= interval '0'),
  rpo              interval check (rpo >= interval '0'),
  -- Recovery time achieved in the most recent test, with its evidence.
  demonstrated_rto interval check (demonstrated_rto >= interval '0'),
  demonstrated_at  timestamptz,
  evidence_uri     text,
  valid_period     tstzrange not null default tstzrange(now(), null),
  created_at       timestamptz not null default now(),
  foreign key (tenant_id, entity_id) references entity (tenant_id, id),
  check (not isempty(valid_period) and not lower_inf(valid_period)),
  check ((demonstrated_rto is null) = (demonstrated_at is null)),
  exclude using gist (entity_id with =, valid_period with &&)
);

-- ---------------------------------------------------------------------------
-- Audit log: append-only, hash-chained per tenant
-- ---------------------------------------------------------------------------

create table audit_log (
  tenant_id    uuid not null references tenant (id),
  seq          bigint generated always as identity primary key,
  occurred_at  timestamptz not null default clock_timestamp(),
  actor        text not null,
  action       text not null,
  subject_type text not null,
  subject_id   text not null,
  detail       jsonb not null default '{}',
  prev_hash    bytea,
  hash         bytea not null
);

create index audit_log_tenant_seq_idx on audit_log (tenant_id, seq desc);

create function app.chain_audit_log() returns trigger
language plpgsql
as $$
begin
  -- Serialise appends per tenant so the chain has a single tail.
  perform pg_advisory_xact_lock(hashtextextended('audit_log:' || new.tenant_id::text, 0));

  select a.hash into new.prev_hash
  from audit_log a
  where a.tenant_id = new.tenant_id
  order by a.seq desc
  limit 1;

  new.hash := sha256(
    coalesce(new.prev_hash, '\x'::bytea)
    || convert_to(
         jsonb_build_array(
           new.tenant_id, new.seq, new.occurred_at at time zone 'UTC', new.actor, new.action,
           new.subject_type, new.subject_id, new.detail
         )::text,
         'UTF8'
       )
  );
  return new;
end;
$$;

create trigger audit_log_chain
  before insert on audit_log
  for each row execute function app.chain_audit_log();

create trigger audit_log_append_only
  before update or delete on audit_log
  for each row execute function app.reject_mutation();

-- ---------------------------------------------------------------------------
-- Current-state views (what we believe now about now)
-- ---------------------------------------------------------------------------

create view entity_current with (security_invoker = true) as
select e.tenant_id, e.id, e.kind, k.pillar, v.id as version_id, v.name, v.description,
       v.attributes, v.source, v.confidence, e.last_observed_at
from entity e
join entity_kind k on k.code = e.kind
join entity_version v on v.entity_id = e.id
where upper_inf(v.recorded_period)
  and v.valid_period @> now();

create view relationship_current with (security_invoker = true) as
select r.tenant_id, r.id, r.type, t.propagates_failure, r.source_entity_id, r.target_entity_id,
       v.id as version_id, v.dependency_mode, v.criticality, v.substitutability, v.failover_time,
       v.attributes, v.source, v.confidence, r.last_observed_at
from relationship r
join relationship_type t on t.code = r.type
join relationship_version v on v.relationship_id = r.id
where upper_inf(v.recorded_period)
  and v.valid_period @> now();

-- ---------------------------------------------------------------------------
-- Row-level security
-- ---------------------------------------------------------------------------

alter table tenant enable row level security;
alter table tenant force row level security;
create policy tenant_isolation on tenant
  using (id = app.current_tenant_id())
  with check (id = app.current_tenant_id());

do $$
declare
  tbl text;
begin
  foreach tbl in array array[
    'entity', 'entity_version', 'relationship', 'relationship_version',
    'connector', 'observation', 'entity_external_ref', 'attestation',
    'important_business_service', 'impact_tolerance', 'recovery_objective',
    'audit_log'
  ] loop
    execute format('alter table %I enable row level security', tbl);
    execute format('alter table %I force row level security', tbl);
    execute format(
      'create policy tenant_isolation on %I
         using (tenant_id = app.current_tenant_id())
         with check (tenant_id = app.current_tenant_id())', tbl);
  end loop;
end;
$$;

