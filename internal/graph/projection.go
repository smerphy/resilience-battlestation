// Package graph holds the in-memory, point-in-time projection of the
// dependency graph and the traversals that run over it.
package graph

import (
	"sort"
	"time"
)

// Attestation states.
const (
	AttestationCurrent    = "current"
	AttestationExpired    = "expired"
	AttestationUnattested = "unattested"
)

// Attestation says whether a named person has confirmed a version, judged at
// the projection's valid time.
type Attestation struct {
	Status     string     `json:"status"`
	AttestedBy *string    `json:"attested_by,omitempty"`
	AttestedAt *time.Time `json:"attested_at,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
}

// NewAttestation derives the state from the latest attestation of a version,
// if any, as seen at the given moment.
func NewAttestation(at time.Time, attestedBy *string, attestedAt, expiresAt *time.Time) Attestation {
	if attestedAt == nil || expiresAt == nil {
		return Attestation{Status: AttestationUnattested}
	}
	status := AttestationExpired
	if expiresAt.After(at) {
		status = AttestationCurrent
	}
	return Attestation{Status: status, AttestedBy: attestedBy, AttestedAt: attestedAt, ExpiresAt: expiresAt}
}

// Entity is one node as believed at the projection's point in time.
type Entity struct {
	ID          string         `json:"id"`
	VersionID   string         `json:"version_id"`
	Kind        string         `json:"kind"`
	Pillar      string         `json:"pillar"`
	Name        string         `json:"name"`
	Description *string        `json:"description,omitempty"`
	Attributes  map[string]any `json:"attributes"`
	Source      string         `json:"source"`
	Confidence  float64        `json:"confidence"`
	Attestation Attestation    `json:"attestation"`
}

// Relationship is one directed edge. It reads "source relies on target".
type Relationship struct {
	ID                string         `json:"id"`
	VersionID         string         `json:"version_id"`
	Type              string         `json:"type"`
	SourceID          string         `json:"source_id"`
	TargetID          string         `json:"target_id"`
	PropagatesFailure bool           `json:"propagates_failure"`
	DependencyMode    string         `json:"dependency_mode"`
	Criticality       string         `json:"criticality"`
	Substitutability  string         `json:"substitutability"`
	FailoverSeconds   *float64       `json:"failover_seconds,omitempty"`
	Attributes        map[string]any `json:"attributes"`
	Source            string         `json:"source"`
	Confidence        float64        `json:"confidence"`
	Attestation       Attestation    `json:"attestation"`
}

const dependencyModeHard = "hard"

// Projection is the graph at one (valid time, transaction time) coordinate.
// It is immutable after construction and safe for concurrent reads.
type Projection struct {
	ValidAt time.Time
	KnownAt time.Time

	entities      map[string]Entity
	relationships []Relationship
	// Adjacency over failure-propagating edges only, as indexes into relationships.
	bySource map[string][]int
	byTarget map[string][]int
}

// NewProjection indexes the given entities and relationships. Relationships
// whose endpoints are not both present are dropped: an edge to an entity that
// did not exist at this point in time cannot carry failure.
func NewProjection(validAt, knownAt time.Time, entities []Entity, relationships []Relationship) *Projection {
	p := &Projection{
		ValidAt:  validAt,
		KnownAt:  knownAt,
		entities: make(map[string]Entity, len(entities)),
		bySource: make(map[string][]int),
		byTarget: make(map[string][]int),
	}
	for _, e := range entities {
		p.entities[e.ID] = e
	}
	for _, r := range relationships {
		if _, ok := p.entities[r.SourceID]; !ok {
			continue
		}
		if _, ok := p.entities[r.TargetID]; !ok {
			continue
		}
		idx := len(p.relationships)
		p.relationships = append(p.relationships, r)
		if r.PropagatesFailure {
			p.bySource[r.SourceID] = append(p.bySource[r.SourceID], idx)
			p.byTarget[r.TargetID] = append(p.byTarget[r.TargetID], idx)
		}
	}
	return p
}

// Entity returns the entity with the given ID.
func (p *Projection) Entity(id string) (Entity, bool) {
	e, ok := p.entities[id]
	return e, ok
}

// Entities returns all entities ordered by kind, then name, then ID.
func (p *Projection) Entities() []Entity {
	out := make([]Entity, 0, len(p.entities))
	for _, e := range p.entities {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return lessEntity(out[i], out[j]) })
	return out
}

// Relationships returns all relationships with both endpoints present.
func (p *Projection) Relationships() []Relationship {
	return append([]Relationship(nil), p.relationships...)
}

// Reached is an entity found by a traversal.
type Reached struct {
	Entity Entity `json:"entity"`
	// Depth is the length of the shortest failure-propagating path.
	Depth int `json:"depth"`
	// HardPath is true when some path consists only of hard dependencies, so
	// a failure at one end takes down the other with no degraded mode between.
	HardPath bool `json:"hard_path"`
}

// Direction selects which way a traversal walks failure-propagating edges.
type Direction int

const (
	// Dependencies walks from an entity to everything it relies on.
	Dependencies Direction = iota
	// Dependents walks from an entity to everything that relies on it.
	Dependents
)

// Traverse returns every entity reachable from start in the given direction
// over failure-propagating relationships. maxDepth <= 0 means unlimited. The
// start entity is not included. Results are ordered by depth, kind, name.
func (p *Projection) Traverse(start string, dir Direction, maxDepth int) []Reached {
	if _, ok := p.entities[start]; !ok {
		return nil
	}
	depths := p.bfs(start, dir, maxDepth, false)
	hard := p.bfs(start, dir, maxDepth, true)

	out := make([]Reached, 0, len(depths))
	for id, depth := range depths {
		_, isHard := hard[id]
		out = append(out, Reached{Entity: p.entities[id], Depth: depth, HardPath: isHard})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Depth != out[j].Depth {
			return out[i].Depth < out[j].Depth
		}
		return lessEntity(out[i].Entity, out[j].Entity)
	})
	return out
}

// bfs returns the shortest distance to each reachable entity, excluding start.
func (p *Projection) bfs(start string, dir Direction, maxDepth int, hardOnly bool) map[string]int {
	adjacency := p.bySource
	if dir == Dependents {
		adjacency = p.byTarget
	}

	depths := make(map[string]int)
	seen := map[string]struct{}{start: {}}
	frontier := []string{start}

	for depth := 1; len(frontier) > 0 && (maxDepth <= 0 || depth <= maxDepth); depth++ {
		var next []string
		for _, id := range frontier {
			for _, idx := range adjacency[id] {
				r := p.relationships[idx]
				if hardOnly && r.DependencyMode != dependencyModeHard {
					continue
				}
				neighbour := r.TargetID
				if dir == Dependents {
					neighbour = r.SourceID
				}
				if _, ok := seen[neighbour]; ok {
					continue
				}
				seen[neighbour] = struct{}{}
				depths[neighbour] = depth
				next = append(next, neighbour)
			}
		}
		frontier = next
	}
	return depths
}

// Map roles.
const (
	RoleFocus      = "focus"
	RoleUpstream   = "upstream"
	RoleDownstream = "downstream"
)

// MapNode is an entity placed relative to the focus of a map.
type MapNode struct {
	Entity Entity `json:"entity"`
	// Role is focus, upstream (relies on the focus) or downstream (the focus
	// relies on it). An entity on a cycle through the focus is downstream.
	Role     string `json:"role"`
	Depth    int    `json:"depth"`
	HardPath bool   `json:"hard_path"`
}

// Map returns the focus entity, everything that relies on it and everything
// it relies on, with every relationship of any type between those entities.
// ok is false when the focus is not in the projection.
func (p *Projection) Map(focus string) (nodes []MapNode, relationships []Relationship, ok bool) {
	start, found := p.entities[focus]
	if !found {
		return nil, nil, false
	}
	included := map[string]struct{}{focus: {}}
	nodes = append(nodes, MapNode{Entity: start, Role: RoleFocus, HardPath: true})

	for _, r := range p.Traverse(focus, Dependencies, 0) {
		included[r.Entity.ID] = struct{}{}
		nodes = append(nodes, MapNode{Entity: r.Entity, Role: RoleDownstream, Depth: r.Depth, HardPath: r.HardPath})
	}
	for _, r := range p.Traverse(focus, Dependents, 0) {
		if _, dup := included[r.Entity.ID]; dup {
			continue
		}
		included[r.Entity.ID] = struct{}{}
		nodes = append(nodes, MapNode{Entity: r.Entity, Role: RoleUpstream, Depth: r.Depth, HardPath: r.HardPath})
	}

	relationships = []Relationship{}
	for _, r := range p.relationships {
		_, hasSource := included[r.SourceID]
		_, hasTarget := included[r.TargetID]
		if hasSource && hasTarget {
			relationships = append(relationships, r)
		}
	}
	return nodes, relationships, true
}

func lessEntity(a, b Entity) bool {
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return a.ID < b.ID
}

// Hop records how a walk first reached an entity.
type Hop struct {
	Depth int
	// From is the previous entity on the shortest path back to the start.
	From string
	// Via is the relationship that was followed.
	Via Relationship
}

// Walk does a breadth-first walk from start over failure-propagating
// relationships that follow accepts, and returns how each entity was first
// reached. The start entity is not included.
func (p *Projection) Walk(start string, dir Direction, follow func(Relationship) bool) map[string]Hop {
	hops := make(map[string]Hop)
	if _, ok := p.entities[start]; !ok {
		return hops
	}
	adjacency := p.bySource
	if dir == Dependents {
		adjacency = p.byTarget
	}
	frontier := []string{start}
	for depth := 1; len(frontier) > 0; depth++ {
		var next []string
		for _, id := range frontier {
			for _, idx := range adjacency[id] {
				r := p.relationships[idx]
				if !follow(r) {
					continue
				}
				neighbour := r.TargetID
				if dir == Dependents {
					neighbour = r.SourceID
				}
				if _, seen := hops[neighbour]; seen || neighbour == start {
					continue
				}
				hops[neighbour] = Hop{Depth: depth, From: id, Via: r}
				next = append(next, neighbour)
			}
		}
		frontier = next
	}
	return hops
}

// PathTo rebuilds the entities on the walk's path from start to target,
// both included. It returns nil when the walk did not reach target.
func (p *Projection) PathTo(hops map[string]Hop, start, target string) []Entity {
	if target == start {
		return []Entity{p.entities[start]}
	}
	hop, ok := hops[target]
	if !ok {
		return nil
	}
	path := make([]Entity, hop.Depth+1)
	for i, id := hop.Depth, target; i > 0; i-- {
		path[i] = p.entities[id]
		id = hops[id].From
	}
	path[0] = p.entities[start]
	return path
}

// Outgoing returns the failure-propagating relationships whose source is id.
func (p *Projection) Outgoing(id string) []Relationship {
	out := make([]Relationship, 0, len(p.bySource[id]))
	for _, idx := range p.bySource[id] {
		out = append(out, p.relationships[idx])
	}
	return out
}
