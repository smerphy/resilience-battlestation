-- Least-privilege group role for the application.
-- The migration role needs CREATEROLE. Deployment creates a login role and
-- grants it membership: grant battlestation_app to <login role>.

do $$
begin
  if not exists (select from pg_roles where rolname = 'battlestation_app') then
    create role battlestation_app nologin nosuperuser nobypassrls;
  end if;
end;
$$;

grant usage on schema public, app to battlestation_app;

grant select on
  resource_pillar, entity_kind, relationship_type, tolerance_metric,
  entity_current, relationship_current
to battlestation_app;

grant select, insert on
  tenant, entity, entity_version, relationship, relationship_version,
  connector, observation, entity_external_ref, attestation,
  important_business_service, impact_tolerance, recovery_objective, audit_log
to battlestation_app;

-- Identity rows: only the observation timestamp moves.
grant update (last_observed_at) on entity, relationship to battlestation_app;

-- Version rows: only supersession, which the immutability trigger also enforces.
grant update (recorded_period) on entity_version, relationship_version to battlestation_app;

grant update on connector to battlestation_app;

-- Regulatory facts are closed by ending their period, never deleted.
grant update (designated_period) on important_business_service to battlestation_app;
grant update (valid_period) on impact_tolerance, recovery_objective to battlestation_app;
