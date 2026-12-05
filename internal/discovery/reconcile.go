package discovery

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// Drift types.
const (
	DriftEntityNew           = "entity_new"
	DriftEntityMatch         = "entity_match"
	DriftEntityChanged       = "entity_changed"
	DriftEntityMissing       = "entity_missing"
	DriftRelationshipNew     = "relationship_new"
	DriftRelationshipMissing = "relationship_missing"
)

// autoApplied are the drift types a connector in auto mode applies without
// review. Matching to an existing record and retiring anything always need a
// person.
var autoApplied = map[string]bool{DriftEntityNew: true, DriftEntityChanged: true, DriftRelationshipNew: true}

// EntityRef names an entity in the graph.
type EntityRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind,omitempty"`
}

// EntityState is what the graph holds for an entity.
type EntityState struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Attributes  map[string]any `json:"attributes"`
}

// RelationshipDetail describes a relationship between two graph entities.
type RelationshipDetail struct {
	Type   string    `json:"type"`
	Source EntityRef `json:"source"`
	Target EntityRef `json:"target"`
}

// Detail is the difference a drift item records: what was observed and what
// the graph held. It holds everything needed to apply the item later.
type Detail struct {
	Observed     *ObservedEntity     `json:"observed,omitempty"`
	Current      *EntityState        `json:"current,omitempty"`
	Candidates   []EntityRef         `json:"candidates,omitempty"`
	Relationship *RelationshipDetail `json:"relationship,omitempty"`
	LastSeenAt   *time.Time          `json:"last_seen_at,omitempty"`
}

// RunStats summarises one reconciliation.
type RunStats struct {
	EntitiesObserved      int `json:"entities_observed"`
	RelationshipsObserved int `json:"relationships_observed"`
	// ObservationsRecorded counts new or changed observations added to the log.
	ObservationsRecorded int `json:"observations_recorded"`
	DriftOpened          int `json:"drift_opened"`
	DriftCleared         int `json:"drift_cleared"`
	AutoApplied          int `json:"auto_applied"`
	DriftOpen            int `json:"drift_open"`
}

type computedItem struct {
	driftType      string
	key            string
	entityID       *string
	relationshipID *string
	detail         Detail
}

type linkedEntity struct {
	entityID   string
	kind       string
	lastSeenAt *time.Time
	// current is nil when the entity has been retired.
	current *EntityState
	source  string
}

type reconciler struct {
	graphWriter
	def   Definition
	stats RunStats
}

// reconcile records the snapshot in the observation log, raises and clears
// drift, and applies what the connector's mode allows.
func (r *reconciler) reconcile(snap Snapshot) error {
	r.stats.EntitiesObserved, r.stats.RelationshipsObserved = len(snap.Entities), len(snap.Relationships)
	if err := r.validate(snap); err != nil {
		return err
	}
	if err := r.recordObservations(snap); err != nil {
		return err
	}

	linked, err := r.loadLinked()
	if err != nil {
		return err
	}
	// A source that suddenly reports nothing is far more likely to be broken
	// than empty. Refuse rather than flag the whole estate as gone.
	if len(snap.Entities) == 0 && len(linked) > 0 {
		return fmt.Errorf("the source returned no entities but %d are linked to it; nothing was changed", len(linked))
	}
	entityItems, err := r.entityDrift(snap, linked)
	if err != nil {
		return err
	}
	if err := r.sync(entityItems, DriftEntityNew, DriftEntityMatch, DriftEntityChanged, DriftEntityMissing); err != nil {
		return err
	}

	// Entities applied automatically above are linked now.
	if linked, err = r.loadLinked(); err != nil {
		return err
	}
	relationshipItems, err := r.relationshipDrift(snap, linked)
	if err != nil {
		return err
	}
	if err := r.sync(relationshipItems, DriftRelationshipNew, DriftRelationshipMissing); err != nil {
		return err
	}
	return r.tx.QueryRow(r.ctx, `
		select count(*) from drift_item where connector_id = $1 and status = 'open'`, r.connectorID).Scan(&r.stats.DriftOpen)
}

// validate rejects kinds and relationship types the taxonomy does not have,
// which would otherwise fail halfway through.
func (r *reconciler) validate(snap Snapshot) error {
	known := func(table string) (map[string]bool, error) {
		rows, err := r.tx.Query(r.ctx, `select code from `+table) // table is a constant
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", table, err)
		}
		codes, err := pgx.CollectRows(rows, pgx.RowTo[string])
		set := make(map[string]bool, len(codes))
		for _, code := range codes {
			set[code] = true
		}
		return set, err
	}
	kinds, err := known("entity_kind")
	if err != nil {
		return err
	}
	types, err := known("relationship_type")
	if err != nil {
		return err
	}
	for _, e := range snap.Entities {
		if !kinds[e.Kind] {
			return fmt.Errorf("connector reported %q with unknown entity kind %q", e.ExternalID, e.Kind)
		}
	}
	for _, rel := range snap.Relationships {
		if !types[rel.Type] {
			return fmt.Errorf("connector reported unknown relationship type %q", rel.Type)
		}
	}
	return nil
}

// recordObservations appends each observation whose content differs from the
// last one logged for the same subject.
func (r *reconciler) recordObservations(snap Snapshot) error {
	rows, err := r.tx.Query(r.ctx, `
		select distinct on (subject, external_id) subject::text, external_id, payload_hash
		from observation where connector_id = $1
		order by subject, external_id, observed_at desc, id desc`, r.connectorID)
	if err != nil {
		return fmt.Errorf("load observation hashes: %w", err)
	}
	latest := map[string][]byte{}
	var subject, externalID string
	var hash []byte
	if _, err := pgx.ForEachRow(rows, []any{&subject, &externalID, &hash}, func() error {
		latest[subject+"\x00"+externalID] = bytes.Clone(hash)
		return nil
	}); err != nil {
		return fmt.Errorf("load observation hashes: %w", err)
	}

	batch := &pgx.Batch{}
	add := func(subject, externalID string, payload any) error {
		body, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("encode observation: %w", err)
		}
		sum := sha256.Sum256(body)
		if bytes.Equal(latest[subject+"\x00"+externalID], sum[:]) {
			return nil
		}
		batch.Queue(`
			insert into observation (tenant_id, connector_id, subject, external_id, observed_at, payload, payload_hash)
			values ($1, $2, $3::observation_subject, $4, now(), $5::jsonb, $6)`,
			r.tenantID, r.connectorID, subject, externalID, string(body), sum[:])
		return nil
	}
	for _, e := range snap.Entities {
		if err := add("entity", e.ExternalID, e); err != nil {
			return err
		}
	}
	for _, rel := range snap.Relationships {
		if err := add("relationship", rel.Key(), rel); err != nil {
			return err
		}
	}
	r.stats.ObservationsRecorded = batch.Len()
	if batch.Len() == 0 {
		return nil
	}
	if err := r.tx.SendBatch(r.ctx, batch).Close(); err != nil {
		return fmt.Errorf("record observations: %w", err)
	}
	return nil
}

// loadLinked returns the entities linked to this connector by external ID.
func (r *reconciler) loadLinked() (map[string]linkedEntity, error) {
	rows, err := r.tx.Query(r.ctx, `
		select x.external_id, x.entity_id::text, e.kind, x.last_seen_at,
		       v.name, coalesce(v.description, ''), v.attributes, v.source::text
		from entity_external_ref x
		join entity e on e.id = x.entity_id
		left join entity_version v on v.entity_id = e.id and upper_inf(v.recorded_period) and v.valid_period @> now()
		where x.connector_id = $1`, r.connectorID)
	if err != nil {
		return nil, fmt.Errorf("load linked entities: %w", err)
	}
	defer rows.Close()
	linked := map[string]linkedEntity{}
	for rows.Next() {
		var externalID string
		var l linkedEntity
		var name, description, source *string
		var attrs []byte
		if err := rows.Scan(&externalID, &l.entityID, &l.kind, &l.lastSeenAt, &name, &description, &attrs, &source); err != nil {
			return nil, fmt.Errorf("read linked entity: %w", err)
		}
		if name != nil {
			l.current = &EntityState{Name: *name, Description: *description}
			l.source = *source
			if err := json.Unmarshal(attrs, &l.current.Attributes); err != nil {
				return nil, fmt.Errorf("decode attributes: %w", err)
			}
		}
		linked[externalID] = l
	}
	return linked, rows.Err()
}

// matchKey is how names are compared when looking for an existing record of
// an observed entity: case, spacing and punctuation are ignored.
func matchKey(kind, name string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(name) {
		if unicode.IsLetter(c) || unicode.IsDigit(c) {
			b.WriteRune(c)
		}
	}
	return kind + "\x00" + b.String()
}

func (r *reconciler) entityDrift(snap Snapshot, linked map[string]linkedEntity) ([]computedItem, error) {
	// Unlinked entities of the same kind and name are candidates for a match.
	rows, err := r.tx.Query(r.ctx, `
		select c.id::text, c.kind, c.name from entity_current c
		where not exists (select from entity_external_ref x where x.entity_id = c.id and x.connector_id = $1)
		order by c.name, c.id`, r.connectorID)
	if err != nil {
		return nil, fmt.Errorf("load match candidates: %w", err)
	}
	candidates := map[string][]EntityRef{}
	var ref EntityRef
	if _, err := pgx.ForEachRow(rows, []any{&ref.ID, &ref.Kind, &ref.Name}, func() error {
		key := matchKey(ref.Kind, ref.Name)
		candidates[key] = append(candidates[key], EntityRef{ID: ref.ID, Name: ref.Name, Kind: ref.Kind})
		return nil
	}); err != nil {
		return nil, fmt.Errorf("load match candidates: %w", err)
	}

	var items []computedItem
	seen := make(map[string]bool, len(snap.Entities))
	var seenIDs []string
	for i := range snap.Entities {
		e := snap.Entities[i]
		seen[e.ExternalID] = true
		link, isLinked := linked[e.ExternalID]
		switch {
		case !isLinked:
			if found := candidates[matchKey(e.Kind, e.Name)]; len(found) > 0 {
				items = append(items, computedItem{driftType: DriftEntityMatch, key: e.ExternalID, detail: Detail{Observed: &e, Candidates: found}})
			} else {
				items = append(items, computedItem{driftType: DriftEntityNew, key: e.ExternalID, detail: Detail{Observed: &e}})
			}
			continue
		case link.current == nil:
			// Retired here, but the source reports it again.
			items = append(items, computedItem{driftType: DriftEntityChanged, key: e.ExternalID, entityID: &link.entityID, detail: Detail{Observed: &e}})
		case link.source == "observed" && !sameEntity(*link.current, e):
			items = append(items, computedItem{driftType: DriftEntityChanged, key: e.ExternalID, entityID: &link.entityID,
				detail: Detail{Observed: &e, Current: link.current}})
		}
		// A record that a person declared stays as declared: the link only
		// shows that the source still sees it.
		seenIDs = append(seenIDs, link.entityID)
	}

	if len(seenIDs) > 0 {
		if _, err := r.tx.Exec(r.ctx, `
			update entity_external_ref set last_seen_at = now()
			where connector_id = $1 and entity_id = any($2::uuid[])`, r.connectorID, seenIDs); err != nil {
			return nil, fmt.Errorf("record sightings: %w", err)
		}
		if _, err := r.tx.Exec(r.ctx, `
			update entity set last_observed_at = now() where id = any($1::uuid[])`, seenIDs); err != nil {
			return nil, fmt.Errorf("record sightings: %w", err)
		}
	}

	for externalID, link := range linked {
		if seen[externalID] || link.current == nil {
			continue
		}
		entityID := link.entityID
		items = append(items, computedItem{driftType: DriftEntityMissing, key: externalID, entityID: &entityID,
			detail: Detail{Current: &EntityState{Name: link.current.Name, Attributes: map[string]any{}}, LastSeenAt: link.lastSeenAt}})
	}
	return items, nil
}

func sameEntity(current EntityState, observed ObservedEntity) bool {
	if current.Name != observed.Name || current.Description != observed.Description {
		return false
	}
	// Compare as JSON values so that number types do not matter.
	a, _ := json.Marshal(current.Attributes)
	b, _ := json.Marshal(observed.Attributes)
	var av, bv any
	_ = json.Unmarshal(a, &av)
	_ = json.Unmarshal(b, &bv)
	return reflect.DeepEqual(av, bv)
}

func (r *reconciler) relationshipDrift(snap Snapshot, linked map[string]linkedEntity) ([]computedItem, error) {
	type existing struct {
		id      string
		current bool
	}
	rows, err := r.tx.Query(r.ctx, `
		select r.id::text, r.type, r.source_entity_id::text, r.target_entity_id::text,
		       exists (select from relationship_current c where c.id = r.id)
		from relationship r`)
	if err != nil {
		return nil, fmt.Errorf("load relationships: %w", err)
	}
	graph := map[string]existing{}
	var id, relType, sourceID, targetID string
	var current bool
	if _, err := pgx.ForEachRow(rows, []any{&id, &relType, &sourceID, &targetID, &current}, func() error {
		graph[relType+" "+sourceID+" "+targetID] = existing{id: id, current: current}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("load relationships: %w", err)
	}

	names := map[string]string{}
	for _, e := range snap.Entities {
		names[e.ExternalID] = e.Name
	}
	refOf := func(externalID string, link linkedEntity) EntityRef {
		name := names[externalID]
		if link.current != nil {
			name = link.current.Name
		}
		return EntityRef{ID: link.entityID, Name: name, Kind: link.kind}
	}

	var items []computedItem
	var seenIDs []string
	for _, rel := range snap.Relationships {
		source, okSource := linked[rel.Source]
		target, okTarget := linked[rel.Target]
		// A relationship waits until both of its ends are in the graph.
		if !okSource || !okTarget || source.current == nil || target.current == nil || source.entityID == target.entityID {
			continue
		}
		if found, ok := graph[rel.Type+" "+source.entityID+" "+target.entityID]; ok && found.current {
			seenIDs = append(seenIDs, found.id)
			continue
		}
		items = append(items, computedItem{driftType: DriftRelationshipNew, key: rel.Key(), detail: Detail{
			Relationship: &RelationshipDetail{Type: rel.Type, Source: refOf(rel.Source, source), Target: refOf(rel.Target, target)},
		}})
	}
	for _, id := range seenIDs {
		if err := r.sawRelationship(id); err != nil {
			return nil, err
		}
	}
	if len(seenIDs) > 0 {
		if _, err := r.tx.Exec(r.ctx, `
			update relationship set last_observed_at = now() where id = any($1::uuid[])`, seenIDs); err != nil {
			return nil, fmt.Errorf("record relationship sightings: %w", err)
		}
	}

	// Entities linked to this connector that it did not report this time.
	absent := map[string]bool{}
	for externalID, link := range linked {
		if _, reported := names[externalID]; !reported {
			absent[link.entityID] = true
		}
	}

	// Relationships this connector reported before and does not report now.
	rows, err = r.tx.Query(r.ctx, `
		select c.id::text, c.type, x.last_seen_at, s.id::text, s.name, s.kind, t.id::text, t.name, t.kind
		from relationship_external_ref x
		join relationship_current c on c.id = x.relationship_id
		join entity_current s on s.id = c.source_entity_id
		join entity_current t on t.id = c.target_entity_id
		where x.connector_id = $1 and x.last_seen_at < now()`, r.connectorID)
	if err != nil {
		return nil, fmt.Errorf("load missing relationships: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var relationshipID string
		var lastSeen time.Time
		var d RelationshipDetail
		if err := rows.Scan(&relationshipID, &d.Type, &lastSeen, &d.Source.ID, &d.Source.Name, &d.Source.Kind,
			&d.Target.ID, &d.Target.Name, &d.Target.Kind); err != nil {
			return nil, fmt.Errorf("read missing relationship: %w", err)
		}
		// When an end has itself gone missing, that is the item to decide:
		// retiring the entity retires this with it.
		if absent[d.Source.ID] || absent[d.Target.ID] {
			continue
		}
		items = append(items, computedItem{driftType: DriftRelationshipMissing, key: relationshipID, relationshipID: &relationshipID,
			detail: Detail{Relationship: &d, LastSeenAt: &lastSeen}})
	}
	return items, rows.Err()
}

// sync makes the open drift items of the given types match what was computed:
// new differences are opened, vanished ones cleared, and a difference a person
// dismissed stays dismissed until it changes. In auto mode the low-risk items
// are then applied.
func (r *reconciler) sync(items []computedItem, types ...string) error {
	type stored struct {
		id          string
		status      string
		fingerprint []byte
	}
	// The latest item per subject, open or not.
	rows, err := r.tx.Query(r.ctx, `
		select distinct on (type, subject_key) type::text, subject_key, id::text, status::text, fingerprint
		from drift_item
		where connector_id = $1 and type::text = any($2::text[])
		order by type, subject_key, detected_at desc, (status = 'open') desc`, r.connectorID, types)
	if err != nil {
		return fmt.Errorf("load drift: %w", err)
	}
	latest := map[string]stored{}
	var driftType, key string
	var s stored
	if _, err := pgx.ForEachRow(rows, []any{&driftType, &key, &s.id, &s.status, &s.fingerprint}, func() error {
		latest[driftType+"\x00"+key] = stored{id: s.id, status: s.status, fingerprint: bytes.Clone(s.fingerprint)}
		return nil
	}); err != nil {
		return fmt.Errorf("load drift: %w", err)
	}

	type openItem struct {
		id   string
		item computedItem
	}
	var open []openItem
	for _, item := range items {
		body, err := json.Marshal(item.detail)
		if err != nil {
			return fmt.Errorf("encode drift detail: %w", err)
		}
		sum := sha256.Sum256(body)
		mapKey := item.driftType + "\x00" + item.key
		previous, exists := latest[mapKey]
		delete(latest, mapKey)
		switch {
		case exists && previous.status == "open":
			if !bytes.Equal(previous.fingerprint, sum[:]) {
				if _, err := r.tx.Exec(r.ctx, `
					update drift_item set detail = $2::jsonb, fingerprint = $3, entity_id = $4, relationship_id = $5
					where id = $1`, previous.id, string(body), sum[:], item.entityID, item.relationshipID); err != nil {
					return fmt.Errorf("update drift item: %w", err)
				}
			}
			open = append(open, openItem{previous.id, item})
		case exists && previous.status == "dismissed" && bytes.Equal(previous.fingerprint, sum[:]):
			// Already decided, and nothing has changed since.
		default:
			var id string
			if err := r.tx.QueryRow(r.ctx, `
				insert into drift_item (tenant_id, connector_id, type, subject_key, entity_id, relationship_id, detail, fingerprint)
				values ($1, $2, $3::drift_type, $4, $5, $6, $7::jsonb, $8)
				returning id::text`,
				r.tenantID, r.connectorID, item.driftType, item.key, item.entityID, item.relationshipID,
				string(body), sum[:]).Scan(&id); err != nil {
				return fmt.Errorf("open drift item: %w", err)
			}
			r.stats.DriftOpened++
			open = append(open, openItem{id, item})
		}
	}

	// Whatever is still open but was not computed this time has gone away.
	for _, leftover := range latest {
		if leftover.status != "open" {
			continue
		}
		if _, err := r.tx.Exec(r.ctx, `
			update drift_item set status = 'cleared', resolved_at = now() where id = $1`, leftover.id); err != nil {
			return fmt.Errorf("clear drift item: %w", err)
		}
		r.stats.DriftCleared++
	}

	if r.def.Mode != ModeAuto {
		return nil
	}
	for _, o := range open {
		if !autoApplied[o.item.driftType] {
			continue
		}
		if err := r.accept(o.id, o.item.driftType, o.item.key, o.item.entityID, o.item.relationshipID, o.item.detail, AcceptOptions{}); err != nil {
			return fmt.Errorf("apply %s %s: %w", o.item.driftType, o.item.key, err)
		}
		r.stats.AutoApplied++
	}
	return nil
}
