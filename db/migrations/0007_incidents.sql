-- Live incidents: what is failing now, which important business services are
-- disrupted and for how long against their tolerance, the timeline, and
-- drafts of regulatory notifications.

create type incident_status as enum ('open', 'resolved', 'closed');
create type incident_severity as enum ('sev1', 'sev2', 'sev3', 'sev4');
create type incident_reportability as enum ('undetermined', 'reportable', 'not_reportable');

create table incident (
  tenant_id     uuid not null references tenant (id),
  id            uuid primary key default gen_random_uuid(),
  -- Where the incident came from: 'manual', or the incident tool that sent it.
  source        text not null default 'manual' check (btrim(source) <> ''),
  external_id   text,
  external_url  text,
  title         text not null check (btrim(title) <> ''),
  description   text not null default '',
  severity      incident_severity not null default 'sev3',
  status        incident_status not null default 'open',
  -- When disruption began, which can be before anyone noticed.
  started_at    timestamptz not null,
  detected_at   timestamptz not null default now(),
  resolved_at   timestamptz,
  closed_at     timestamptz,
  root_cause    text not null default '',
  lessons       text not null default '',
  -- Whether the firm has decided the incident meets a regulatory reporting
  -- threshold. The initial report is due from the time of that decision.
  reportability            incident_reportability not null default 'undetermined',
  reportability_decided_at timestamptz,
  reportability_decided_by text,
  reportability_note       text not null default '',
  -- The tolerance position when the incident was resolved, kept as evidence.
  final_position jsonb,
  created_at    timestamptz not null default now(),
  created_by    text not null,
  updated_at    timestamptz not null default now(),
  updated_by    text not null,
  unique (tenant_id, id),
  check ((source = 'manual') = (external_id is null)),
  check (resolved_at is null or resolved_at >= started_at),
  check ((status = 'open') = (resolved_at is null)),
  check ((status = 'closed') = (closed_at is not null)),
  check (status <> 'closed' or (btrim(root_cause) <> '' and btrim(lessons) <> '')),
  check ((reportability = 'undetermined') = (reportability_decided_at is null))
);

create unique index incident_external_idx on incident (tenant_id, source, external_id) where external_id is not null;
create index incident_status_idx on incident (tenant_id, status, started_at desc);

-- What is reported to be failing. Ended, not deleted, when it turns out not
-- to be involved.
create table incident_entity (
  tenant_id   uuid not null,
  id          uuid primary key default gen_random_uuid(),
  incident_id uuid not null,
  entity_id   uuid not null,
  added_at    timestamptz not null default now(),
  added_by    text not null,
  removed_at  timestamptz,
  removed_by  text,
  foreign key (tenant_id, incident_id) references incident (tenant_id, id),
  foreign key (tenant_id, entity_id) references entity (tenant_id, id),
  check ((removed_at is null) = (removed_by is null))
);

create unique index incident_entity_active_idx on incident_entity (tenant_id, incident_id, entity_id) where removed_at is null;

create type incident_impact_level as enum ('disrupted', 'degraded');

-- A period in which a business service was confirmed disrupted or degraded.
-- The tolerance clock counts the disrupted periods.
create table incident_service_impact (
  tenant_id   uuid not null,
  id          uuid primary key default gen_random_uuid(),
  incident_id uuid not null,
  service_id  uuid not null,
  level       incident_impact_level not null,
  started_at  timestamptz not null,
  ended_at    timestamptz,
  declared_at timestamptz not null default now(),
  declared_by text not null,
  ended_by    text,
  note        text not null default '',
  foreign key (tenant_id, incident_id) references incident (tenant_id, id),
  foreign key (tenant_id, service_id) references entity (tenant_id, id),
  check (ended_at is null or ended_at > started_at),
  check ((ended_at is null) = (ended_by is null))
);

create unique index incident_service_impact_open_idx
  on incident_service_impact (tenant_id, incident_id, service_id) where ended_at is null;
create index incident_service_impact_incident_idx on incident_service_impact (tenant_id, incident_id, started_at);

-- The timeline. Append-only.
create table incident_event (
  tenant_id   uuid not null,
  id          uuid primary key default gen_random_uuid(),
  incident_id uuid not null,
  at          timestamptz not null default now(),
  actor       text not null,
  kind        text not null check (btrim(kind) <> ''),
  detail      jsonb not null default '{}' check (jsonb_typeof(detail) = 'object'),
  -- The sending tool's id for the event, so a redelivery is ignored.
  external_event_id text,
  foreign key (tenant_id, incident_id) references incident (tenant_id, id)
);

create index incident_event_incident_idx on incident_event (tenant_id, incident_id, at);
create unique index incident_event_external_idx
  on incident_event (tenant_id, incident_id, external_event_id) where external_event_id is not null;

create trigger incident_event_append_only
  before update or delete on incident_event
  for each row execute function app.reject_mutation();

create type incident_notification_phase as enum ('initial', 'intermediate', 'final');

-- A drafted regulatory notification. The content never changes; a later
-- draft is a new row. Sending happens outside this system and is recorded.
create table incident_notification (
  tenant_id    uuid not null,
  id           uuid primary key default gen_random_uuid(),
  incident_id  uuid not null,
  phase        incident_notification_phase not null,
  content      text not null check (btrim(content) <> ''),
  generated_at timestamptz not null default now(),
  generated_by text not null,
  sent_at      timestamptz,
  sent_by      text,
  sent_to      text,
  foreign key (tenant_id, incident_id) references incident (tenant_id, id),
  check ((sent_at is null) = (sent_by is null)),
  check (sent_at is null or coalesce(btrim(sent_to), '') <> '')
);

create index incident_notification_incident_idx on incident_notification (tenant_id, incident_id, generated_at);

do $$
declare
  tbl text;
begin
  foreach tbl in array array['incident', 'incident_entity', 'incident_service_impact', 'incident_event', 'incident_notification'] loop
    execute format('alter table %I enable row level security', tbl);
    execute format('alter table %I force row level security', tbl);
    execute format(
      'create policy tenant_isolation on %I
         using (tenant_id = app.current_tenant_id())
         with check (tenant_id = app.current_tenant_id())', tbl);
  end loop;
end;
$$;

grant select, insert on incident, incident_entity, incident_service_impact, incident_event, incident_notification
  to battlestation_app;
grant update (title, description, severity, status, started_at, resolved_at, closed_at, root_cause, lessons,
              reportability, reportability_decided_at, reportability_decided_by, reportability_note,
              final_position, external_url, updated_at, updated_by)
  on incident to battlestation_app;
grant update (removed_at, removed_by) on incident_entity to battlestation_app;
grant update (ended_at, ended_by) on incident_service_impact to battlestation_app;
grant update (sent_at, sent_by, sent_to) on incident_notification to battlestation_app;

-- Remediation can be raised against an incident.
alter type remediation_subject add value 'incident';
