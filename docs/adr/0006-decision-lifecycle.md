# ADR 0006: Proposal and approval lifecycle with four-eyes control

Status: accepted

## Context

Designations and impact tolerances need governance approval. In the first
schema a service had one open row, approved or not, so revising an approved
tolerance would have removed it from force while the revision awaited
approval.

## Decision

- Each row has a status: proposed, approved, rejected or withdrawn.
- Only approved rows are in force. An exclusion constraint over approved rows
  prevents two being in force together.
- A service has at most one open proposal, per metric for tolerances.
- Approving a proposal closes the row it replaces in the same transaction.
- Proposals are immutable. To change one, withdraw it and propose again.
- The approver must differ from the proposer. A check constraint enforces
  this, and the API refuses it first with a clear message.
- A tolerance can be approved only for a service whose designation is
  approved.
- A trigger allows only the legal transitions and forbids deletes.

## Consequences

- The value in force never lapses while a change is under review.
- The comparison of proposer and approver is by recorded name (email, else
  subject). Two accounts for one person would defeat it; that is an identity
  provider control.
- Bulk import can record an approval made elsewhere, for example by a board
  committee, as long as the named approver is not the importing actor.
- Rejected and withdrawn rows are kept as history but not shown in the UI yet.
