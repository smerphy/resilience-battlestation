-- Smoke test for the first-cut schema. Runs in one transaction and rolls back.
-- Run as a superuser or the schema owner:
--   psql -d <db> -v ON_ERROR_STOP=1 -f db/tests/smoke.sql

begin;

create role battlestation_smoke nologin nosuperuser nobypassrls;
grant usage on schema public, app to battlestation_smoke;
grant select, insert, update, delete on all tables in schema public to battlestation_smoke;

-- Tenants are created by a privileged path; bypass policies for setup only.
set local row_security = off;
alter table tenant no force row level security;
insert into tenant (id, slug, name) values
  ('00000000-0000-0000-0000-00000000000a', 'bank-a', 'Bank A'),
  ('00000000-0000-0000-0000-00000000000b', 'bank-b', 'Bank B');
alter table tenant force row level security;
set local row_security = on;

set local role battlestation_smoke;

create function pg_temp.expect_error(stmt text, expected_state text, label text) returns void
language plpgsql
as $$
begin
  begin
    execute stmt;
  exception when others then
    if sqlstate = expected_state then
      raise notice 'ok: %', label;
      return;
    end if;
    raise exception 'FAIL: % raised % (%), expected %', label, sqlstate, sqlerrm, expected_state;
  end;
  raise exception 'FAIL: % did not raise', label;
end;
$$;

create function pg_temp.expect(cond boolean, label text) returns void
language plpgsql
as $$
begin
  if cond is not true then
    raise exception 'FAIL: %', label;
  end if;
  raise notice 'ok: %', label;
end;
$$;

-- 1. Fail closed with no tenant set.
select pg_temp.expect((select count(*) from tenant) = 0, 'no tenant set sees no tenants');

-- 2. Build a small graph as tenant A.
set local app.tenant_id = '00000000-0000-0000-0000-00000000000a';

insert into entity (tenant_id, id, kind) values
  ('00000000-0000-0000-0000-00000000000a', '10000000-0000-0000-0000-000000000001', 'business_service'),
  ('00000000-0000-0000-0000-00000000000a', '10000000-0000-0000-0000-000000000002', 'application');

insert into entity_version (tenant_id, id, entity_id, name, source, recorded_by, valid_period, recorded_period) values
  ('00000000-0000-0000-0000-00000000000a', '20000000-0000-0000-0000-000000000001',
   '10000000-0000-0000-0000-000000000001', 'Faster Payments (outbound)', 'declared', 'smoke',
   tstzrange(now() - interval '1 day', null), tstzrange(now() - interval '1 day', null)),
  ('00000000-0000-0000-0000-00000000000a', '20000000-0000-0000-0000-000000000002',
   '10000000-0000-0000-0000-000000000002', 'Payments gateway', 'observed', 'smoke',
   tstzrange(now() - interval '1 day', null), tstzrange(now() - interval '1 day', null));

insert into relationship (tenant_id, id, type, source_entity_id, target_entity_id) values
  ('00000000-0000-0000-0000-00000000000a', '30000000-0000-0000-0000-000000000001', 'depends_on',
   '10000000-0000-0000-0000-000000000001', '10000000-0000-0000-0000-000000000002');

insert into relationship_version (tenant_id, relationship_id, source, recorded_by, valid_period, recorded_period) values
  ('00000000-0000-0000-0000-00000000000a', '30000000-0000-0000-0000-000000000001', 'declared', 'smoke',
   tstzrange(now() - interval '1 day', null), tstzrange(now() - interval '1 day', null));

select pg_temp.expect((select count(*) from entity_current) = 2, 'tenant A sees two current entities');
select pg_temp.expect((select count(*) from relationship_current where propagates_failure) = 1,
                      'tenant A sees one current failure-propagating relationship');

-- 3. Bitemporal constraints.
select pg_temp.expect_error($s$
  insert into entity_version (tenant_id, entity_id, name, source, recorded_by)
  values ('00000000-0000-0000-0000-00000000000a', '10000000-0000-0000-0000-000000000002', 'Duplicate', 'declared', 'smoke')
$s$, '23P01', 'overlapping current version rejected');

select pg_temp.expect_error($s$
  update entity_version set name = 'Renamed in place' where id = '20000000-0000-0000-0000-000000000002'
$s$, '23001', 'in-place edit of a version rejected');

select pg_temp.expect_error($s$
  delete from entity_version where id = '20000000-0000-0000-0000-000000000002'
$s$, '23001', 'version delete rejected');

-- Correct supersession: close the old belief, record the new one.
update entity_version
   set recorded_period = tstzrange(lower(recorded_period), now())
 where id = '20000000-0000-0000-0000-000000000002';

insert into entity_version (tenant_id, entity_id, name, source, recorded_by, valid_period)
values ('00000000-0000-0000-0000-00000000000a', '10000000-0000-0000-0000-000000000002',
        'Payments gateway v2', 'observed', 'smoke', tstzrange(now() - interval '1 day', null));

select pg_temp.expect(
  (select name from entity_current where id = '10000000-0000-0000-0000-000000000002') = 'Payments gateway v2',
  'superseding version becomes current');

select pg_temp.expect_error($s$
  update entity_version set recorded_period = tstzrange(lower(recorded_period), now() + interval '1 hour')
   where id = '20000000-0000-0000-0000-000000000002'
$s$, '23001', 'superseded version is immutable');

-- 4. Regulatory facts: propose, then approve by someone else.
insert into impact_tolerance (tenant_id, id, service_entity_id, metric, threshold, rationale, proposed_by)
values ('00000000-0000-0000-0000-00000000000a', '40000000-0000-0000-0000-000000000001',
        '10000000-0000-0000-0000-000000000001', 'max_duration', 14400,
        'Customers cannot make urgent payments beyond four hours', 'alice');

select pg_temp.expect_error($s$
  insert into impact_tolerance (tenant_id, service_entity_id, metric, threshold, rationale, proposed_by)
  values ('00000000-0000-0000-0000-00000000000a', '10000000-0000-0000-0000-000000000001',
          'max_duration', 7200, 'Second open proposal', 'alice')
$s$, '23505', 'second open proposal for the same metric rejected');

select pg_temp.expect_error($s$
  update impact_tolerance set threshold = 1 where id = '40000000-0000-0000-0000-000000000001'
$s$, '23001', 'editing a proposal rejected');

select pg_temp.expect_error($s$
  update impact_tolerance set status = 'approved', decided_by = 'alice', decided_at = now()
   where id = '40000000-0000-0000-0000-000000000001'
$s$, '23514', 'self-approval rejected');

update impact_tolerance
   set status = 'approved', decided_by = 'bob', decided_at = now(), valid_period = tstzrange(now(), null)
 where id = '40000000-0000-0000-0000-000000000001';

select pg_temp.expect_error($s$
  insert into impact_tolerance (tenant_id, service_entity_id, metric, threshold, rationale, proposed_by, status, decided_by, decided_at)
  values ('00000000-0000-0000-0000-00000000000a', '10000000-0000-0000-0000-000000000001',
          'max_duration', 7200, 'Conflicting approved threshold', 'alice', 'approved', 'bob', now())
$s$, '23P01', 'second approved tolerance in force for the same metric rejected');

select pg_temp.expect_error($s$
  update impact_tolerance set status = 'withdrawn' where id = '40000000-0000-0000-0000-000000000001'
$s$, '23001', 'approved tolerance cannot change status');

select pg_temp.expect_error($s$
  delete from impact_tolerance where id = '40000000-0000-0000-0000-000000000001'
$s$, '23001', 'tolerance delete rejected');

select pg_temp.expect_error($s$
  insert into attestation (tenant_id, attested_by, expires_at)
  values ('00000000-0000-0000-0000-00000000000a', 'smoke', now() + interval '90 days')
$s$, '23514', 'attestation with no subject rejected');

-- 5. Audit chain.
insert into audit_log (tenant_id, actor, action, subject_type, subject_id) values
  ('00000000-0000-0000-0000-00000000000a', 'smoke', 'entity.create', 'entity', '10000000-0000-0000-0000-000000000001');
insert into audit_log (tenant_id, actor, action, subject_type, subject_id) values
  ('00000000-0000-0000-0000-00000000000a', 'smoke', 'entity.create', 'entity', '10000000-0000-0000-0000-000000000002');

select pg_temp.expect(
  (select bool_and(prev_hash is not distinct from expected_prev)
     from (select prev_hash, lag(hash) over (order by seq) as expected_prev from audit_log) c),
  'audit chain links each entry to the previous hash');

select pg_temp.expect_error($s$ update audit_log set actor = 'tampered' $s$, '23001', 'audit log update rejected');
select pg_temp.expect_error($s$ delete from audit_log $s$, '23001', 'audit log delete rejected');

-- 5b. Discovery: one open drift item per subject, and decisions are final.
insert into connector (tenant_id, id, kind, name) values
  ('00000000-0000-0000-0000-00000000000a', '40000000-0000-0000-0000-000000000001', 'backstage', 'smoke-catalogue');

insert into drift_item (tenant_id, id, connector_id, type, subject_key, detail, fingerprint) values
  ('00000000-0000-0000-0000-00000000000a', '50000000-0000-0000-0000-000000000001',
   '40000000-0000-0000-0000-000000000001', 'entity_new', 'component:default/x', '{}', sha256('a'));

select pg_temp.expect_error($s$
  insert into drift_item (tenant_id, connector_id, type, subject_key, detail, fingerprint) values
    ('00000000-0000-0000-0000-00000000000a', '40000000-0000-0000-0000-000000000001',
     'entity_new', 'component:default/x', '{}', sha256('b'))
$s$, '23505', 'second open drift item for one subject rejected');

select pg_temp.expect_error($s$
  update drift_item set status = 'dismissed', resolved_at = now(), resolved_by = 'smoke'
  where id = '50000000-0000-0000-0000-000000000001'
$s$, '23514', 'dismissing drift without a reason rejected');

update drift_item set status = 'dismissed', resolved_at = now(), resolved_by = 'smoke', note = 'Not ours.'
where id = '50000000-0000-0000-0000-000000000001';

select pg_temp.expect_error($s$
  update drift_item set status = 'accepted' where id = '50000000-0000-0000-0000-000000000001'
$s$, 'P0001', 'resolved drift item cannot be changed');

insert into connector_run (tenant_id, connector_id, started_by) values
  ('00000000-0000-0000-0000-00000000000a', '40000000-0000-0000-0000-000000000001', 'smoke');
select pg_temp.expect_error($s$
  insert into connector_run (tenant_id, connector_id, started_by) values
    ('00000000-0000-0000-0000-00000000000a', '40000000-0000-0000-0000-000000000001', 'smoke')
$s$, '23505', 'second concurrent run of one connector rejected');

-- Scenario testing: test records are immutable, remediation closes consistently.
insert into scenario (tenant_id, id, name, category, entity_ids, created_by, updated_by) values
  ('00000000-0000-0000-0000-00000000000a', '50000000-0000-0000-0000-000000000001', 'Smoke scenario',
   'technology_failure', array['10000000-0000-0000-0000-000000000002']::uuid[], 'smoke', 'smoke');
insert into scenario_test (tenant_id, id, scenario_id, scenario_revision, scenario, test_type, valid_at, performed_by, result, worst_status) values
  ('00000000-0000-0000-0000-00000000000a', '50000000-0000-0000-0000-000000000002', '50000000-0000-0000-0000-000000000001',
   1, '{}', 'simulation', now(), 'smoke', '{}', 'breach');
select pg_temp.expect_error($s$
  update scenario_test set worst_status = 'unaffected'
$s$, '23001', 'scenario test record cannot be changed');
select pg_temp.expect_error($s$
  insert into scenario (tenant_id, name, category, entity_ids, created_by, updated_by) values
    ('00000000-0000-0000-0000-00000000000a', 'Empty scenario', 'other', '{}', 'smoke', 'smoke')
$s$, '23514', 'scenario with nothing failing rejected');
insert into remediation_action (tenant_id, id, subject_type, subject_ref, subject_title, title, owner, due_date, created_by, updated_by) values
  ('00000000-0000-0000-0000-00000000000a', '50000000-0000-0000-0000-000000000003', 'scenario_test',
   '50000000-0000-0000-0000-000000000002', 'Smoke scenario', 'Fix it', 'Someone', current_date, 'smoke', 'smoke');
select pg_temp.expect_error($s$
  update remediation_action set status = 'risk_accepted', closed_at = now()
$s$, '23514', 'risk accepted without a reason rejected');
select pg_temp.expect_error($s$
  update remediation_action set status = 'done'
$s$, '23514', 'closed action without a closing time rejected');

-- Incidents: status and its timestamps agree, the timeline is immutable.
insert into incident (tenant_id, id, title, started_at, created_by, updated_by) values
  ('00000000-0000-0000-0000-00000000000a', '60000000-0000-0000-0000-000000000001', 'Smoke incident', now() - interval '1 hour', 'smoke', 'smoke');
insert into incident_event (tenant_id, incident_id, actor, kind) values
  ('00000000-0000-0000-0000-00000000000a', '60000000-0000-0000-0000-000000000001', 'smoke', 'opened');
select pg_temp.expect_error($s$
  update incident_event set actor = 'someone else'
$s$, '23001', 'incident timeline entry cannot be changed');
select pg_temp.expect_error($s$
  update incident set status = 'resolved'
$s$, '23514', 'resolved incident without a resolution time rejected');
select pg_temp.expect_error($s$
  update incident set status = 'closed', resolved_at = now(), closed_at = now()
$s$, '23514', 'incident closed without root cause and lessons rejected');
insert into incident_service_impact (tenant_id, incident_id, service_id, level, started_at, declared_by) values
  ('00000000-0000-0000-0000-00000000000a', '60000000-0000-0000-0000-000000000001', '10000000-0000-0000-0000-000000000002', 'disrupted', now() - interval '1 hour', 'smoke');
select pg_temp.expect_error($s$
  insert into incident_service_impact (tenant_id, incident_id, service_id, level, started_at, declared_by) values
    ('00000000-0000-0000-0000-00000000000a', '60000000-0000-0000-0000-000000000001', '10000000-0000-0000-0000-000000000002', 'degraded', now(), 'smoke')
$s$, '23505', 'second open impact on one service rejected');

-- 5b. The third-party register.
insert into entity (tenant_id, id, kind) values
  ('00000000-0000-0000-0000-00000000000a', '10000000-0000-0000-0000-0000000000f1', 'third_party');
insert into firm_profile (tenant_id, legal_name, updated_by) values ('00000000-0000-0000-0000-00000000000a', 'Bank A plc', 'smoke');
insert into third_party_arrangement (tenant_id, reference, provider_entity_id, title, start_date, owner, created_by, updated_by) values
  ('00000000-0000-0000-0000-00000000000a', 'REF-1', '10000000-0000-0000-0000-0000000000f1', 'Hosting', '2024-01-01', 'smoke', 'smoke', 'smoke');

select pg_temp.expect_error($s$
  insert into third_party_arrangement (tenant_id, reference, provider_entity_id, title, start_date, owner, created_by, updated_by) values
    ('00000000-0000-0000-0000-00000000000a', 'REF-1', '10000000-0000-0000-0000-0000000000f1', 'Again', '2024-01-01', 'smoke', 'smoke', 'smoke')
$s$, '23505', 'duplicate arrangement reference rejected');
select pg_temp.expect_error($s$
  update third_party_arrangement set material = true where reference = 'REF-1'
$s$, '23514', 'material arrangement without a rationale rejected');
select pg_temp.expect_error($s$
  update third_party_arrangement set audit_outcome = 'satisfactory' where reference = 'REF-1'
$s$, '23514', 'audit outcome without an audit date rejected');
select pg_temp.expect_error($s$
  update firm_profile set lei = 'NOT-AN-LEI'
$s$, '23514', 'malformed LEI rejected');

-- 6. Tenant isolation.
set local app.tenant_id = '00000000-0000-0000-0000-00000000000b';

select pg_temp.expect((select count(*) from entity) = 0, 'tenant B sees none of tenant A''s entities');
select pg_temp.expect((select count(*) from entity_current) = 0, 'tenant B sees nothing through views');
select pg_temp.expect((select count(*) from audit_log) = 0, 'tenant B sees none of tenant A''s audit log');
select pg_temp.expect((select count(*) from drift_item) + (select count(*) from connector_run) = 0,
  'tenant B sees none of tenant A''s drift or runs');
select pg_temp.expect((select count(*) from scenario) + (select count(*) from scenario_test) + (select count(*) from remediation_action) = 0,
  'tenant B sees none of tenant A''s scenarios, tests or actions');
select pg_temp.expect((select count(*) from incident) + (select count(*) from incident_event) + (select count(*) from incident_service_impact) = 0,
  'tenant B sees none of tenant A''s incidents');

select pg_temp.expect((select count(*) from third_party_arrangement) + (select count(*) from firm_profile) = 0,
  'tenant B sees none of tenant A''s arrangements or firm profile');

select pg_temp.expect_error($s$
  insert into entity (tenant_id, kind) values ('00000000-0000-0000-0000-00000000000a', 'application')
$s$, '42501', 'tenant B cannot write rows for tenant A');

insert into entity (tenant_id, id, kind) values
  ('00000000-0000-0000-0000-00000000000b', '10000000-0000-0000-0000-0000000000b1', 'application');

select pg_temp.expect_error($s$
  insert into relationship (tenant_id, type, source_entity_id, target_entity_id)
  values ('00000000-0000-0000-0000-00000000000b', 'depends_on',
          '10000000-0000-0000-0000-0000000000b1', '10000000-0000-0000-0000-000000000002')
$s$, '23503', 'cross-tenant relationship rejected by composite foreign key');

rollback;
