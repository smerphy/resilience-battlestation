# Architecture

## Stack

| Layer | Choice | Reason |
|---|---|---|
| Backend | Go | Connector-heavy, concurrent I/O, single static binary for self-hosted installs |
| System of record | PostgreSQL 15 or later | See [ADR 0001](adr/0001-postgres-as-system-of-record.md) |
| Frontend | React and TypeScript | Standard, with a strong graph visualisation ecosystem |
| Graph layout | ELK for layered layout, React Flow for rendering | Layered layout suits customer-down views |
| API | HTTP and JSON, described by OpenAPI | Simple to integrate and audit |

## Components

```
connectors ──> observation log ──> reconciler ──> bitemporal graph (Postgres)
                                                        │
                              ┌─────────────────────────┼──────────────────────┐
                              v                         v                      v
                       analysis engine            API and web UI        evidence generator
                  (in-memory projection)      (maps, attestation)     (self-assessment, RoI)
```

| Component | Responsibility |
|---|---|
| Connectors | Pull from a source system and emit observations. No graph writes. |
| Observation log | Append-only record of everything connectors reported |
| Reconciler | Match observations to entities, create new versions, flag drift |
| Analysis engine | Load a point-in-time projection into memory and run traversals and simulations |
| Evidence generator | Render regulatory documents from a point-in-time projection |

The analysis engine works on an in-memory projection because enterprise estates
are in the range of 10^5 to 10^6 nodes, which fits in memory comfortably and
makes simulation fast.

## Security baseline

The map describes a firm's weaknesses, so it is a high-value target.

| Control | Approach |
|---|---|
| Authentication | OIDC single sign-on, SCIM provisioning |
| Authorisation | Three roles today (viewer, editor, approver), mapped from an OIDC claim. Scoping by business service comes later. |
| Four eyes | A proposal is approved by someone other than its proposer, enforced by a database check |
| Tenant isolation | Row-level security on every table, see [ADR 0002](adr/0002-tenancy.md) |
| Audit | Append-only, hash-chained audit log |
| Secrets | Connector credentials are referenced, never stored: an environment variable or mounted file for tokens, the workload role for AWS |
| Data residency | UK region by default, self-hosted option |
| Person data | People appear in the graph, so UK GDPR applies. Store role and contact data only. |

## Database access

- The application connects as a role that is not a superuser and does not have
  `BYPASSRLS`.
- Each transaction runs `SET LOCAL app.tenant_id = '<uuid>'`. With no setting,
  every policy evaluates to false and no rows are visible.
- Migrations run as a separate owner role. Row-level security is forced, so the
  owner is also subject to policies.
- The application role, `battlestation_app`, can insert and read. It can update
  only the columns that supersede a version or end a period, and cannot delete.

## Deployment

One instance per firm, defined entirely in infrastructure as code with a single
configuration surface. A second instance should be a deployment, not a project.
