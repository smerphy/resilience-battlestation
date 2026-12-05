package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// backstageConfig is the stored configuration of a Backstage connector.
type backstageConfig struct {
	// BaseURL is the Backstage backend, for example https://backstage.example.
	BaseURL string `json:"base_url"`
	// SkipComponentTypes are spec.type values not treated as applications.
	// Defaults to library and documentation.
	SkipComponentTypes []string `json:"skip_component_types"`
	// ResourceTypeKinds maps a Resource's spec.type to an entity kind, ahead
	// of the built-in rules. An empty kind skips the type.
	ResourceTypeKinds map[string]string `json:"resource_type_kinds"`
}

// backstage reads components, resources and groups from the Backstage
// software catalog. Users, systems, domains and locations are not imported.
// APIs are not entities here: a component that consumes an API depends on the
// components that provide it.
type backstage struct {
	base   *url.URL
	token  string
	skip   map[string]bool
	kinds  map[string]string
	client *http.Client
}

const (
	backstagePageSize    = 500
	backstageMaxPages    = 400
	backstageMaxBodySize = 64 << 20
)

func newBackstage(raw json.RawMessage, token string) (*backstage, error) {
	var cfg backstageConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return nil, err
	}
	base, err := url.Parse(strings.TrimRight(cfg.BaseURL, "/"))
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Scheme != "http") {
		return nil, fmt.Errorf("backstage: base_url %q must be an http or https URL", cfg.BaseURL)
	}
	if cfg.SkipComponentTypes == nil {
		cfg.SkipComponentTypes = []string{"library", "documentation"}
	}
	b := &backstage{
		base: base, token: token, skip: map[string]bool{}, kinds: map[string]string{},
		client: &http.Client{
			Timeout: 60 * time.Second,
			// The token must not follow a redirect to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	for _, t := range cfg.SkipComponentTypes {
		b.skip[strings.ToLower(t)] = true
	}
	for t, kind := range cfg.ResourceTypeKinds {
		b.kinds[strings.ToLower(t)] = kind
	}
	return b, nil
}

type backstageEntity struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name        string `json:"name"`
		Namespace   string `json:"namespace"`
		Title       string `json:"title"`
		Description string `json:"description"`
	} `json:"metadata"`
	Spec struct {
		Type      string `json:"type"`
		Lifecycle string `json:"lifecycle"`
		System    string `json:"system"`
	} `json:"spec"`
	Relations []struct {
		Type      string `json:"type"`
		TargetRef string `json:"targetRef"`
	} `json:"relations"`
}

// ref is the catalog's own identifier, such as component:default/payments.
func (e backstageEntity) ref() string {
	namespace := e.Metadata.Namespace
	if namespace == "" {
		namespace = "default"
	}
	return strings.ToLower(e.Kind + ":" + namespace + "/" + e.Metadata.Name)
}

func (b *backstage) Discover(ctx context.Context) (Snapshot, error) {
	items, err := b.fetchAll(ctx)
	if err != nil {
		return Snapshot{}, err
	}

	var snap Snapshot
	// providers lists the components behind each API.
	providers := map[string][]string{}
	kept := map[string]backstageEntity{}
	for _, item := range items {
		ref := item.ref()
		kind := b.entityKind(item)
		if kind == "" {
			continue
		}
		kept[ref] = item
		name := item.Metadata.Title
		if name == "" {
			name = item.Metadata.Name
		}
		attrs := map[string]any{"catalog_ref": ref}
		for key, value := range map[string]string{
			"type": item.Spec.Type, "lifecycle": item.Spec.Lifecycle, "system": item.Spec.System,
		} {
			if value != "" {
				attrs[key] = value
			}
		}
		snap.Entities = append(snap.Entities, ObservedEntity{
			ExternalID: ref, Kind: kind, Name: name, Description: item.Metadata.Description, Attributes: attrs,
		})
		for _, rel := range item.Relations {
			if rel.Type == "providesApi" {
				api := strings.ToLower(rel.TargetRef)
				providers[api] = append(providers[api], ref)
			}
		}
	}

	for ref, item := range kept {
		for _, rel := range item.Relations {
			target := strings.ToLower(rel.TargetRef)
			switch rel.Type {
			case "dependsOn":
				snap.Relationships = append(snap.Relationships, ObservedRelationship{Type: "depends_on", Source: ref, Target: target})
			case "ownedBy":
				if strings.HasPrefix(target, "group:") {
					snap.Relationships = append(snap.Relationships, ObservedRelationship{Type: "owned_by", Source: ref, Target: target})
				}
			case "consumesApi":
				for _, provider := range providers[target] {
					snap.Relationships = append(snap.Relationships, ObservedRelationship{Type: "depends_on", Source: ref, Target: provider})
				}
			}
		}
	}
	return snap, nil
}

// entityKind maps a catalog entity to an entity kind, or "" to skip it.
func (b *backstage) entityKind(e backstageEntity) string {
	specType := strings.ToLower(e.Spec.Type)
	switch strings.ToLower(e.Kind) {
	case "component":
		if b.skip[specType] {
			return ""
		}
		return "application"
	case "group":
		return "team"
	case "resource":
		if kind, ok := b.kinds[specType]; ok {
			return kind
		}
		for _, hint := range []string{"database", "db", "bucket", "storage", "cache", "queue", "topic", "stream", "table"} {
			if strings.Contains(specType, hint) {
				return "datastore"
			}
		}
		for _, hint := range []string{"network", "vpc", "subnet", "dns", "cdn", "gateway", "load-balancer", "loadbalancer"} {
			if strings.Contains(specType, hint) {
				return "network_segment"
			}
		}
		return "compute"
	default:
		return ""
	}
}

func (b *backstage) fetchAll(ctx context.Context) ([]backstageEntity, error) {
	var all []backstageEntity
	cursor := ""
	for page := 0; page < backstageMaxPages; page++ {
		query := url.Values{"limit": {fmt.Sprint(backstagePageSize)}}
		if cursor == "" {
			query["filter"] = []string{"kind=component", "kind=resource", "kind=group"}
		} else {
			query.Set("cursor", cursor)
		}
		var body struct {
			Items    []backstageEntity `json:"items"`
			PageInfo struct {
				NextCursor string `json:"nextCursor"`
			} `json:"pageInfo"`
		}
		if err := b.get(ctx, "/api/catalog/entities/by-query?"+query.Encode(), &body); err != nil {
			return nil, err
		}
		all = append(all, body.Items...)
		cursor = body.PageInfo.NextCursor
		if cursor == "" {
			return all, nil
		}
	}
	return nil, errors.New("backstage: catalog has more pages than the connector will read")
}

func (b *backstage) get(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.base.String()+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if b.token != "" {
		req.Header.Set("Authorization", "Bearer "+b.token)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("backstage: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("backstage: catalog returned status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, backstageMaxBodySize)).Decode(dst); err != nil {
		return fmt.Errorf("backstage: decode catalog response: %w", err)
	}
	return nil
}
