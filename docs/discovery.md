# Discovery

Connectors read source systems and compare what they report with the map.
They never change the map directly. Each difference becomes a **drift item**
that a person accepts into the map or dismisses.

## How a run works

1. The connector reads its source and returns a complete snapshot: entities
   and the relationships between them.
2. Each observation that differs from the last one logged is appended to the
   observation log.
3. The snapshot is compared with the map and drift items are opened, updated
   or cleared.
4. In `auto` mode the low-risk items are applied at once.

A run that fails changes nothing. A source that returns no entities while
some are linked to it fails the run: it is more likely broken than empty.
Only one run of a connector happens at a time, across all server instances.

## Drift items

| Type | Meaning | Accepting it |
|---|---|---|
| New entity | The source reports something the map does not have | Adds it, marked as observed |
| Possible match | The source reports something with the same kind and name as an unlinked record | Links the two and keeps the record as it is, or adds a new record |
| Changed at source | The source reports a different name, description or attributes for a record the connector created | Updates the record from now. The earlier version stays in history. |
| No longer reported | A linked record is missing from the snapshot | Retires it and its relationships from now |
| New relationship | The source reports a relationship between two linked records | Adds it as a hard dependency with no substitute |
| Relationship no longer reported | A relationship the connector reported before is missing | Retires it from now |

Rules that keep the map trustworthy:

- **Declared records stay declared.** When a connector's entity is linked to
  a record a person entered, the connector never changes that record. The
  link shows that the source still sees it.
- **Existing relationships are never overwritten.** A connector cannot observe
  how strong a dependency is, so it only adds relationships that are missing.
- **Names are compared loosely to suggest a match, never to make one.** Case,
  spacing and punctuation are ignored. A person confirms every match.
- **Nothing is retired without a person**, in either mode.
- **A dismissal holds** until what the source reports changes.
- Anything added or changed is a new version, so it needs attesting.
- A relationship appears only once both of its ends are in the map.

Every run, acceptance and dismissal is written to the audit log.

## Modes

| Mode | Behaviour |
|---|---|
| `review` (default) | Every difference waits for a person |
| `auto` | New entities, new relationships and changes to records the connector created are applied without review. Matches and retirements still wait. |

Start in `review`. Move a connector to `auto` once its matches are resolved
and its output is trusted.

## Configuring connectors

Connectors are defined in a YAML file and applied by an operator. There is no
API to create or change one, because a connector makes the server call a URL.

```
battlestation connectors-apply connectors.yaml
```

See [the example](../data/synthetic-bank/discovery/connectors.yaml). Applying
the file creates or updates connectors by name. A connector left out of the
file is untouched; set `enabled: false` to stop one.

| Field | Meaning |
|---|---|
| `name` | Lower-case identifier, unique in the tenant |
| `kind` | `backstage` or `aws_config`. Cannot change once created. |
| `mode` | `review` or `auto` |
| `interval` | How often the server runs it, at least `5m`. Omit to run only on demand. |
| `secret_ref` | Where the server finds the credential: `env:NAME` or `file:/path`. The credential is never stored. |
| `config` | Settings for the kind, below |

Runs start from the server's scheduler, from the Discovery page, or from a job
with `battlestation discover [name ...]`. Set
`BATTLESTATION_DISCOVERY_SCHEDULER=off` to rely on jobs alone.

Set `BATTLESTATION_DRIFT_WEBHOOK_URL` to be told when a run finds differences
to review. The message carries counts only, with a `text` field that chat
webhooks display.

## Backstage

Reads the software catalog through `GET /api/catalog/entities/by-query`.

| Config | Meaning |
|---|---|
| `base_url` | Backstage backend URL (required) |
| `skip_component_types` | Component `spec.type` values to leave out. Default `library`, `documentation`. |
| `resource_type_kinds` | Maps a Resource `spec.type` to an entity kind, ahead of the built-in rules |

`secret_ref` holds a token sent as a bearer token, if the catalog needs one.

| Catalog | Map |
|---|---|
| Component | Application |
| Resource | Datastore, network segment or compute, by `spec.type` |
| Group | Team |
| `dependsOn` | Depends on |
| `ownedBy` a group | Owned by |
| `consumesApi` | Depends on each component that provides the API |

Users, systems, domains and APIs are not imported.

## AWS Config

Reads the resource inventory with an AWS Config advanced query. AWS Config
must be recording in the accounts and regions of interest.

| Config | Meaning |
|---|---|
| `region` | Region to query (required) |
| `aggregator` | Configuration aggregator name, to cover every account and region it collects |
| `tag_attributes` | Tag keys copied onto entities. Other tags are ignored so that tag churn does not create versions. |
| `endpoint` | Service endpoint override, for a VPC endpoint |

Credentials come from the AWS default chain, so use a role attached to the
workload. It needs `config:SelectResourceConfig`, or
`config:SelectAggregateResourceConfig` with an aggregator.

| AWS | Map |
|---|---|
| EC2 instances, EKS and ECS clusters | Compute |
| Lambda functions | Application |
| RDS instances and clusters, DynamoDB tables, S3 buckets, ElastiCache replication groups | Datastore |
| Application and network load balancers | Network device |
| VPCs | Network segment |
| Each region in use | Facility, supplied by Amazon Web Services |
| A resource contained in a VPC | Runs on that VPC |

Every resource runs on its region, so regional and provider concentration show
in the analysis once the regions are linked to services.

## Adding a connector kind

Implement `discovery.Connector` (one method, `Discover`), return entities with
stable external IDs, and register the kind in `discovery.Build`. Reconciliation,
drift, scheduling and the UI need no change.
