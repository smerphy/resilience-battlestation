# Web UI

The UI is organised around the important business service, because that is
the unit the regulation is written in. The dependency graph is one view of a
service, not the way in.

## Screens

| Screen | Route | What it answers |
|---|---|---|
| Resilience posture | `#/posture` (home) | Where does the firm stand? One row per important business service, one column each for impact tolerance, proof in testing, mapping, vulnerabilities, remediation and incidents. |
| Service page | `#/service/{id}` | What does this service rely on, where is it weak, and is it inside tolerance right now? |
| Service map | `#/map/{id}` | What relies on what? The graph, focused on any entity. |
| Vulnerabilities, Scenario testing, Remediation, Incidents | | Work across all services. |
| Third parties | `#/third-parties` | Which providers do services rely on, what does the register say about each, what is missing, and what would go in the returns? |
| Designations and tolerances, Attestations, Discovery | | The records behind the board. |

Navigation is a sidebar: the posture board, each important business service
with its overall level, then the cross-service pages. `Ctrl K` (`⌘K` on a Mac)
opens a search across pages, services and every entity on the map.

## The posture board

Every cell is a level (critical, needs attention, good, nothing recorded)
with words beside it, computed on the server by `GET /v1/posture` so the board
and any other consumer agree. A cell links to the place that signal is worked
on. A service's overall level is its worst cell.

Under the table: the cells that need attention, worst first; the dependencies
most services share; and business services that are not designated.

## The service page

- **Open incident.** When an incident affects the service, its tolerance clock
  sits at the top. A prediction from the map is dashed and says nobody has
  confirmed it ([ADR 0009](adr/0009-people-confirm-service-disruption.md)).
- **Delivery chain.** Everything the service relies on, in columns by kind of
  resource, ordered as a request travels: channels, processes, technology,
  information, facilities, people, third parties. Each item carries its
  findings. "Only weak points" hides items with none. Columns of names stay
  readable at any size; a graph of the same thing does not. The graph is one
  toggle away.
- **Weak points, scenario tests, tolerances and evidence, open remediation.**

Attestation is evidence about the map rather than a weakness in the service,
so an unattested item is marked but does not count as a weak point.

## The map

Two views of the same entities: dependencies (top to bottom, what relies on
what) and data flows (left to right, what data moves where).

- **Nodes** carry a glyph and colour for their pillar, their name, and their
  worst finding as an icon with its title. The focus is the one inverted node.
  An entity named as failing by an open incident pulses.
- **Edges** follow the route the layout engine chose, so parallel edges run
  side by side, not on top of each other. Critical dependencies are heavier,
  soft ones dashed.
- **Pointing at or selecting a node** lights everything connected to it, in
  both directions, and dims the rest.
- **Data flows** are coloured and labelled by data asset, with a padlock on
  restricted data and the jurisdiction where one is recorded. The dots travel
  in the direction the data moves.
- **"Only weak points"** keeps the focus, entities with findings, and the
  entities on the shortest path between them.
- **Opening.** A map too large to fit at a readable size opens on its focus at
  a readable zoom. The overview in the corner shows the whole and can be
  dragged.

Motion stops when the system asks for reduced motion.

## Conventions

- Status is never colour alone: an icon and words always go with it.
- Light and dark follow the system setting.
- Below 900px the sidebar folds behind a Menu button and pages scroll as one.
- "View as at" applies to every screen. Changes are disabled in the past.
