-- Proposal and approval lifecycle for designations and impact tolerances.
--
-- Before: one open row per service (and metric), approved or not.
-- After:  a row is proposed, then approved, rejected or withdrawn. Only
--         approved rows are in force, so a proposal never displaces the
--         approved value until someone other than the proposer approves it.

create type decision_status as enum ('proposed', 'approved', 'rejected', 'withdrawn');

-- The owner must see every tenant's rows to backfill them.
alter table important_business_service no force row level security;
alter table impact_tolerance no force row level security;

do $$
declare
  tbl text;
  con text;
begin
  foreach tbl in array array['important_business_service', 'impact_tolerance'] loop
    execute format('alter table %I rename column approved_by to decided_by', tbl);
    execute format('alter table %I rename column approved_at to decided_at', tbl);
    execute format(
      'alter table %I
         add column status decision_status,
         add column proposed_by text,
         add column decision_note text', tbl);
    execute format(
      'update %I set
         status = case when decided_by is null then ''proposed'' else ''approved'' end::decision_status,
         proposed_by = ''unknown (recorded before lifecycle tracking)''', tbl);
    execute format(
      'alter table %I
         alter column status set not null,
         alter column status set default ''proposed'',
         alter column proposed_by set not null,
         add check (btrim(proposed_by) <> ''''),
         add check ((status = ''proposed'') = (decided_by is null)),
         -- Four eyes: nobody approves their own proposal.
         add check (status <> ''approved'' or decided_by <> proposed_by)', tbl);

    -- Replace the all-rows exclusion constraint with one over approved rows.
    for con in
      select conname from pg_constraint where conrelid = tbl::regclass and contype = 'x'
    loop
      execute format('alter table %I drop constraint %I', tbl, con);
    end loop;
  end loop;
end;
$$;

alter table important_business_service
  add constraint important_business_service_in_force_excl
  exclude using gist (service_entity_id with =, designated_period with &&)
  where (status = 'approved');

alter table impact_tolerance
  add constraint impact_tolerance_in_force_excl
  exclude using gist (service_entity_id with =, metric with =, valid_period with &&)
  where (status = 'approved');

create unique index important_business_service_one_proposal
  on important_business_service (tenant_id, service_entity_id)
  where status = 'proposed';

create unique index impact_tolerance_one_proposal
  on impact_tolerance (tenant_id, service_entity_id, metric)
  where status = 'proposed';

alter table important_business_service force row level security;
alter table impact_tolerance force row level security;

-- Legal changes:
--   proposed -> approved | rejected | withdrawn, content unchanged
--   approved -> approved with its period closed
--   anything else is immutable; nothing is deleted.
-- TG_ARGV[0] names the table's period column.
create function app.enforce_decision_lifecycle() returns trigger
language plpgsql
as $$
declare
  period_col constant text := tg_argv[0];
  decision_cols constant text[] := array['status', 'decided_by', 'decided_at', 'decision_note', period_col];
  old_period tstzrange;
  new_period tstzrange;
begin
  if tg_op = 'DELETE' then
    raise exception '% rows cannot be deleted', tg_table_name using errcode = 'restrict_violation';
  end if;

  old_period := (to_jsonb(old) ->> period_col)::tstzrange;
  new_period := (to_jsonb(new) ->> period_col)::tstzrange;

  if old.status = 'proposed' then
    if new.status = 'proposed' then
      raise exception '% proposal % cannot be edited; withdraw it and propose again', tg_table_name, old.id
        using errcode = 'restrict_violation';
    end if;
    if (to_jsonb(new) - decision_cols) <> (to_jsonb(old) - decision_cols) then
      raise exception '% proposal % content cannot change when it is decided', tg_table_name, old.id
        using errcode = 'restrict_violation';
    end if;
    if new.status <> 'approved' and new_period <> old_period then
      raise exception '% proposal % period may only change on approval', tg_table_name, old.id
        using errcode = 'restrict_violation';
    end if;
    return new;
  end if;

  if old.status = 'approved'
     and (to_jsonb(new) - period_col) = (to_jsonb(old) - period_col)
     and upper_inf(old_period) and not upper_inf(new_period)
     and lower(new_period) = lower(old_period) then
    return new;
  end if;

  raise exception '% row % is % and immutable', tg_table_name, old.id, old.status
    using errcode = 'restrict_violation';
end;
$$;

create trigger important_business_service_lifecycle
  before update or delete on important_business_service
  for each row execute function app.enforce_decision_lifecycle('designated_period');

create trigger impact_tolerance_lifecycle
  before update or delete on impact_tolerance
  for each row execute function app.enforce_decision_lifecycle('valid_period');

grant update (status, decided_by, decided_at, decision_note, designated_period)
  on important_business_service to battlestation_app;
grant update (status, decided_by, decided_at, decision_note, valid_period)
  on impact_tolerance to battlestation_app;
