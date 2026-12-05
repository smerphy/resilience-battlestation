# ADR 0004: Regulatory layer as versioned data

Status: accepted

## Context

Rules change, and different firms fall under different regimes. Hard-coding
obligations, taxonomies and report layouts would tie each change to a release.

## Decision

Represent the following as data, shipped as versioned content packs:

- pillars, entity kinds and relationship types
- tolerance metric types
- obligations and their mapping to evidence (planned)
- report templates (planned)

Semantics the analysis engine branches on, such as dependency mode and
substitutability, stay as database enums.

## Reasons

- A rule change or a new regime is a content update.
- Each firm enables the packs that apply to it.
- Generated evidence can state which content version produced it.

## Consequences

- Content packs need their own versioning and review process.
- Analysis code must be generic over kinds and use properties such as
  `propagates_failure`, not kind names.
