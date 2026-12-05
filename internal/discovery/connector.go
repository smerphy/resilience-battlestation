// Package discovery pulls entities and relationships from source systems and
// reconciles them with the graph. Connectors only read. Differences become
// drift items, which a person or the connector's policy applies.
package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

// ObservedEntity is one thing a source system reports.
type ObservedEntity struct {
	// ExternalID identifies the entity within its connector and must be stable
	// between runs.
	ExternalID  string         `json:"external_id"`
	Kind        string         `json:"kind"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Attributes  map[string]any `json:"attributes"`
}

// ObservedRelationship links two entities reported by the same connector.
type ObservedRelationship struct {
	Type   string `json:"type"`
	Source string `json:"source"`
	Target string `json:"target"`
}

// Key identifies the relationship within its connector.
func (r ObservedRelationship) Key() string {
	return r.Type + " " + r.Source + " " + r.Target
}

// Snapshot is everything a connector can see in one run. It must be complete:
// anything absent is treated as gone.
type Snapshot struct {
	Entities      []ObservedEntity
	Relationships []ObservedRelationship
}

// normalise sorts the snapshot, drops duplicates and relationships whose ends
// were not reported, and rejects malformed entries.
func (s *Snapshot) normalise() error {
	seen := make(map[string]bool, len(s.Entities))
	entities := s.Entities[:0]
	for _, e := range s.Entities {
		e.ExternalID, e.Name = strings.TrimSpace(e.ExternalID), strings.TrimSpace(e.Name)
		if e.ExternalID == "" || e.Name == "" || e.Kind == "" {
			return fmt.Errorf("connector reported an entity without an id, name or kind: %+v", e)
		}
		if seen[e.ExternalID] {
			continue
		}
		seen[e.ExternalID] = true
		if e.Attributes == nil {
			e.Attributes = map[string]any{}
		}
		entities = append(entities, e)
	}
	sort.Slice(entities, func(i, j int) bool { return entities[i].ExternalID < entities[j].ExternalID })
	s.Entities = entities

	seenRel := make(map[string]bool, len(s.Relationships))
	relationships := s.Relationships[:0]
	for _, r := range s.Relationships {
		if !seen[r.Source] || !seen[r.Target] || r.Source == r.Target || seenRel[r.Key()] {
			continue
		}
		seenRel[r.Key()] = true
		relationships = append(relationships, r)
	}
	sort.Slice(relationships, func(i, j int) bool { return relationships[i].Key() < relationships[j].Key() })
	s.Relationships = relationships
	return nil
}

// Connector reads one source system.
type Connector interface {
	Discover(ctx context.Context) (Snapshot, error)
}

// Connector kinds.
const (
	KindBackstage = "backstage"
	KindAWSConfig = "aws_config"
)

// Kinds lists the connector kinds that can be configured.
var Kinds = []string{KindAWSConfig, KindBackstage}

// Build constructs the connector for a stored definition. secretRef names
// where the credential is held; the credential itself is never stored.
func Build(kind string, config json.RawMessage, secretRef string) (Connector, error) {
	secret, err := resolveSecret(secretRef)
	if err != nil {
		return nil, err
	}
	switch kind {
	case KindBackstage:
		return newBackstage(config, secret)
	case KindAWSConfig:
		if secretRef != "" {
			return nil, errors.New("aws_config takes no secret_ref: it uses the AWS default credential chain")
		}
		return newAWSConfig(config)
	default:
		return nil, fmt.Errorf("unknown connector kind %q", kind)
	}
}

// decodeConfig reads a connector's settings and rejects unknown ones.
func decodeConfig(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("connector config: %w", err)
	}
	return nil
}

// resolveSecret reads a credential from where secretRef points:
// "env:NAME" or "file:/path". An empty reference means no credential.
func resolveSecret(ref string) (string, error) {
	scheme, location, found := strings.Cut(ref, ":")
	switch {
	case ref == "":
		return "", nil
	case !found || location == "":
		return "", fmt.Errorf("secret_ref %q must be env:NAME or file:/path", ref)
	case scheme == "env":
		value := os.Getenv(location)
		if value == "" {
			return "", fmt.Errorf("secret_ref %s: environment variable is not set", ref)
		}
		return value, nil
	case scheme == "file":
		raw, err := os.ReadFile(location)
		if err != nil {
			return "", fmt.Errorf("secret_ref %s: %w", ref, err)
		}
		if value := strings.TrimSpace(string(raw)); value != "" {
			return value, nil
		}
		return "", fmt.Errorf("secret_ref %s: file is empty", ref)
	default:
		return "", fmt.Errorf("secret_ref %q must be env:NAME or file:/path", ref)
	}
}
