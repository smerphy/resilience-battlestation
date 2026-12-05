-- Discovery: scheduled connector runs, per-connector sightings, and drift
-- between what connectors observe and what the graph records.

alter table connector
  add column mode text not null default 'review' check (mode in ('review', 'auto')),
  add column run_interval interval check (run_interval >= interval '5 minutes');

comment on column connector.mode is
  'review: every difference waits for a person. auto: additions and changes to records the connector created are applied without review.';

-- When this connector last reported the entity.
alter table entity_external_ref add column last_seen_at timestamptz;

-- Relationships a connector has reported, so that it can notice one going away.
create table relationship_external_ref (
  tenant_id       uuid not null,
  connector_id    uuid not null,
  relationship_id uuid not null,
  created_at      timestamptz not null default now(),
  last_seen_at    timestamptz not null default now(),
  primary key (tenant_id, connector_id, relationship_id),
  foreign key (tenant_id, connector_id) references connector (tenant_id, id),
  foreign key (tenant_id, relationship_id) references relationship (tenant_id, id)
);

create type connector_run_status as enum ('running', 'succeeded', 'failed');

create table connector_run (
  tenant_id    uuid not null,
  id           uuid primary key default gen_random_uuid(),
  connector_id uuid not null,
  status       connector_run_status not null default 'running',
  started_at   timestamptz not null default now(),
  started_by   text not null,
  finished_at  timestamptz,
  error        text,
  stats        jsonb not null default '{}' check (jsonb_typeof(stats) = 'object'),
  unique (tenant_id, id),
  foreign key (tenant_id, connector_id) references connector (tenant_id, id),
  check ((status = 'running') = (finished_at is null))
);

-- One run of a connector at a time, across every server instance.
create unique index connector_run_one_running_idx on connector_run (connector_id) where status = 'running';
create index connector_run_latest_idx on connector_run (tenant_id, connector_id, started_at desc);

create type drift_type as enum (
  'entity_new', 'entity_match', 'entity_changed', 'entity_missing',
  'relationship_new', 'relationship_missing'
);

-- open: waiting for a person. accepted: applied to the graph. dismissed: a
-- person decided the graph is right. cleared: the difference went away.
create type drift_status as enum ('open', 'accepted', 'dismissed', 'cleared');

create table drift_item (
  tenant_id       uuid not null,
  id              uuid primary key default gen_random_uuid(),
  connector_id    uuid not null,
  type            drift_type not null,
  -- The connector's own identifier for the entity or relationship.
  subject_key     text not null,
  entity_id       uuid,
  relationship_id uuid,
  -- What was observed and what the graph held, enough to apply the item later.
  detail          jsonb not null check (jsonb_typeof(detail) = 'object'),
  -- SHA-256 of the observed difference. A dismissed item is raised again only
  -- when this changes.
  fingerprint     bytea not null check (octet_length(fingerprint) = 32),
  status          drift_status not null default 'open',
  detected_at     timestamptz not null default now(),
  resolved_at     timestamptz,
  resolved_by     text,
  note            text,
  unique (tenant_id, id),
  foreign key (tenant_id, connector_id) references connector (tenant_id, id),
  foreign key (tenant_id, entity_id) references entity (tenant_id, id),
  foreign key (tenant_id, relationship_id) references relationship (tenant_id, id),
  check ((status = 'open') = (resolved_at is null)),
  check (status in ('open', 'cleared') or resolved_by is not null),
  check (status <> 'dismissed' or coalesce(btrim(note), '') <> '')
);

create unique index drift_item_one_open_idx on drift_item (connector_id, type, subject_key) where status = 'open';
create index drift_item_status_idx on drift_item (tenant_id, status, detected_at desc);
create index drift_item_subject_idx on drift_item (tenant_id, connector_id, type, subject_key, detected_at desc);

-- A resolved item is a record of a decision and never changes again.
create function app.enforce_drift_resolution() returns trigger
language plpgsql as $$
begin
  if tg_op = 'DELETE' then
    raise exception 'drift items are never deleted';
  end if;
  if old.status <> 'open' then
    raise exception 'drift item % is already %', old.id, old.status;
  end if;
  if new.connector_id <> old.connector_id or new.type <> old.type or new.subject_key <> old.subject_key
     or new.detected_at <> old.detected_at then
    raise exception 'the identity of a drift item cannot change';
  end if;
  return new;
end;
$$;

create trigger drift_item_resolution
  before update or delete on drift_item
  for each row execute function app.enforce_drift_resolution();

do $$
declare
  tbl text;
begin
  foreach tbl in array array['relationship_external_ref', 'connector_run', 'drift_item'] loop
    execute format('alter table %I enable row level security', tbl);
    execute format('alter table %I force row level security', tbl);
    execute format(
      'create policy tenant_isolation on %I
         using (tenant_id = app.current_tenant_id())
         with check (tenant_id = app.current_tenant_id())', tbl);
  end loop;
end;
$$;

grant select, insert on relationship_external_ref, connector_run, drift_item to battlestation_app;
grant update (last_seen_at) on entity_external_ref, relationship_external_ref to battlestation_app;
grant update (status, finished_at, error, stats) on connector_run to battlestation_app;
grant update (status, resolved_at, resolved_by, note, detail, fingerprint, entity_id, relationship_id)
  on drift_item to battlestation_app;
