# ADR 0002: Single-tenant deployment, tenant-ready data model

Status: accepted

## Context

The first user is one firm. Offering the tool to other firms later should stay
possible. Regulated buyers are likely to want a dedicated instance or a
self-hosted install, not a pooled service.

## Decision

- Deploy one instance per firm.
- Put `tenant_id` on every tenant-owned table, with forced row-level security
  and composite foreign keys that include `tenant_id`.
- Keep reference taxonomy global.
- Keep all firm-specific values in configuration.

## Reasons

- Adding `tenant_id` later means rewriting every table, key and query.
  Adding it now costs one column and one policy.
- Composite foreign keys make cross-tenant references impossible, not just
  invisible.
- Repeatable deployment and configurability matter more than pooling for the
  likely buyers, so that is where the effort goes.

## Deferred

Billing, self-serve onboarding, tenant administration, per-tenant encryption
keys and external certification.

## Consequences

- Every transaction must set `app.tenant_id`. Missing it returns no rows, which
  fails closed.
- Policies add a small cost to every query. Indexes lead with `tenant_id` where
  that matters.
