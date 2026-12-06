# Incidents

During an incident the question is which important business services are
disrupted and how long each has before it breaches its impact tolerance. This
page explains how the tool answers it.

## What is recorded

| Thing | Who records it | Purpose |
|---|---|---|
| What is failing | A person, or the incident tool | The map predicts which services this puts at risk |
| Service impact | A person | Starts and stops a service's tolerance clock |
| Reporting decision | A person | Starts the deadline for the initial regulatory report |
| Notes | A person | Timeline, and the actions listed in notification drafts |
| Resolution | A person | Stops predictions and stores the tolerance position |
| Root cause and lessons | A person | Closes the review; both go into the self-assessment |

The incident tool never starts or stops a tolerance clock, and its
resolution does not resolve the incident here. A page that fires is not proof
that customers cannot be served, and a page that clears is not proof that they
can.

## The tolerance clock

A service is **disrupted** when it is not being delivered, and **degraded**
when it is impaired but delivered. Only disruption runs the clock.

- The time counted is the total of the disrupted periods in the incident. If
  a service is restored and fails again, the periods add up.
- The tolerance is the approved maximum tolerable duration in force now.
- States: within tolerance, approaching (three quarters used), breached, or
  no tolerance set.
- A service the map predicts is affected, and nobody has confirmed, is shown
  separately and timed from the start of the incident as if disrupted
  throughout. This is the cautious reading until someone confirms or the
  incident is resolved.

When the incident is resolved the position is stored with it. Later changes to
the map or to tolerances do not alter it. Reopening discards the stored
position and works it out again.

## Regulatory reporting

Recording that an incident is reportable shows two deadlines:

| Phase | Due |
|---|---|
| Initial | 24 hours after the first decision that the incident is reportable |
| Final | 30 working days after resolution |

Working days are Monday to Friday. Public holidays are not allowed for, so
the real deadline can be later than shown and never earlier.

A notification draft is plain text built from what is recorded: the timeline,
confirmed and predicted services with their tolerance position, the customer
segments who use them, what is failing, third parties involved, notes, and for
the final phase the root cause, lessons and remediation. Items the tool cannot
know are marked `[TO COMPLETE]`. Each draft is stored unchanged; a new draft
is a new record. Nothing is sent from this system. A person submits it and
records that they did.

The drafts follow the three phases of FCA PS26/2 and PRA PS7/26, which apply
from 18 March 2027. Until then, and alongside it, FCA Principle 11 (SUP 15.3)
and PRA Fundamental Rule 7 apply. The 4-hour deadline for payment service
providers is not modelled.

### The report form

The draft is a statement of facts. The report form is the regulators' own
layout: the 43 fields of the main form in the reporting fields document
published with the final rules, in order, for the phase asked for.

Each field has a state:

| State | Meaning |
|---|---|
| From the record | The incident holds the answer |
| Suggested: confirm | Derived from the record or the map, for example the function category or the third parties involved. A person confirms it. |
| To complete | Only a person can answer |
| Not asked | The field is not required in this phase |

Whether a field is required, conditional or optional in a phase is taken
from the reporting fields document, with its wording. The form is not stored;
it is rebuilt from the record each time, and each build is audited as
`incident.report_form`. The CSV lists number, field, requirement, state and
value, for a person to carry into RegData or the PRA's channel.

The FCA's shorter standard report (16 fields) is not produced separately; its
fields are a subset of these. The form's function category list differs from
the third-party register's by letter case in two values, so the two lists are
held separately.

## Connecting an incident tool

Both endpoints are off until their secret is set. Each checks an HMAC-SHA256
signature of the request body and is otherwise unauthenticated, so the secret
must be at least 16 characters and kept in a secret store.

### PagerDuty

Create a V3 webhook subscription that sends incident events to
`https://<host>/hooks/incidents/pagerduty` and set
`BATTLESTATION_PAGERDUTY_WEBHOOK_SECRET` to its signing secret.

| Event | Effect |
|---|---|
| `incident.triggered` and any other incident event for an unknown incident | Opens an incident |
| Any event for a known incident | Adds a timeline entry |
| `incident.resolved` | Adds a timeline entry. The incident stays open. |
| A redelivered event | Ignored |

Priority P1 to P4 becomes severity 1 to 4. Without a priority, high urgency is
severity 2 and anything else severity 3.

The PagerDuty service is matched to the entity whose `pagerduty_service_id`
attribute equals its id, or else whose name equals the service's name:

```yaml
- {key: app-payments-gateway, kind: application, name: Payments gateway,
   attributes: {pagerduty_service_id: PGATEWAY}}
```

If nothing matches, the incident still opens and its timeline says what could
not be matched.

### Any other tool

Post JSON to `https://<host>/hooks/incidents/generic` with the header
`X-Battlestation-Signature: sha256=<hex HMAC-SHA256 of the body>` under
`BATTLESTATION_INCIDENT_WEBHOOK_SECRET`.

```json
{
  "source": "statuspage",
  "external_id": "sp-77",
  "event_id": "delivery-1",
  "event": "triggered",
  "title": "Card authorisation failures",
  "severity": "sev2",
  "url": "https://status.example/incidents/sp-77",
  "started_at": "2026-12-07T09:14:00Z",
  "entities": ["app-card-switch", "Orrin Card Services"]
}
```

`source` and `external_id` identify the incident. `event` defaults to
`triggered`; `resolved` never opens an incident. `entities` are matched by
import key, discovery id or name.
