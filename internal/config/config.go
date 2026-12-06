// Package config reads process configuration from the environment.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/google/uuid"
)

// Auth modes.
const (
	AuthModeOIDC     = "oidc"
	AuthModeDevToken = "dev-token"
)

// Database holds what every subcommand needs.
type Database struct {
	URL string
}

// Server holds what the API server needs.
type Server struct {
	Database     Database
	ListenAddr   string
	TenantID     uuid.UUID
	AuthMode     string
	OIDCIssuer   string
	OIDCAudience string
	// OIDCClientID and OIDCScopes are handed to the web UI for its sign-in.
	OIDCClientID   string
	OIDCScopes     string
	OIDCRolesClaim string
	OIDCRoleMap    map[string]string
	DevToken       string
	// DevApproverToken is an optional second development identity.
	DevApproverToken string
	// DriftWebhookURL, when set, is told when discovery finds differences.
	DriftWebhookURL string
	// DiscoveryScheduler runs connectors on their intervals inside the server.
	DiscoveryScheduler bool

	// PagerDutyWebhookSecret is the signing secret of a PagerDuty webhook
	// subscription. Empty turns the PagerDuty endpoint off.
	PagerDutyWebhookSecret string
	// IncidentWebhookSecret signs the generic incident webhook. Empty turns
	// that endpoint off.
	IncidentWebhookSecret string
}

const (
	minDevTokenLength      = 32
	minWebhookSecretLength = 16
)

// LoadDatabase reads BATTLESTATION_DATABASE_URL.
func LoadDatabase() (Database, error) {
	url := os.Getenv("BATTLESTATION_DATABASE_URL")
	if url == "" {
		return Database{}, errors.New("BATTLESTATION_DATABASE_URL is required")
	}
	return Database{URL: url}, nil
}

// ParseTenantID parses a tenant UUID, falling back to BATTLESTATION_TENANT_ID.
func ParseTenantID(flagValue string) (uuid.UUID, error) {
	raw := strings.TrimSpace(flagValue)
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("BATTLESTATION_TENANT_ID"))
	}
	if raw == "" {
		return uuid.Nil, errors.New("tenant id is required: pass -tenant or set BATTLESTATION_TENANT_ID")
	}
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, fmt.Errorf("tenant id %q is not a valid UUID", raw)
	}
	return id, nil
}

// LoadServer reads and validates the API server configuration.
func LoadServer() (Server, error) {
	db, err := LoadDatabase()
	if err != nil {
		return Server{}, err
	}
	tenantID, err := ParseTenantID("")
	if err != nil {
		return Server{}, err
	}
	cfg := Server{
		Database:     db,
		ListenAddr:   envOr("BATTLESTATION_LISTEN_ADDR", ":8080"),
		TenantID:     tenantID,
		AuthMode:     envOr("BATTLESTATION_AUTH_MODE", AuthModeOIDC),
		OIDCIssuer:   os.Getenv("BATTLESTATION_OIDC_ISSUER"),
		OIDCAudience: os.Getenv("BATTLESTATION_OIDC_AUDIENCE"),
		DevToken:     os.Getenv("BATTLESTATION_DEV_TOKEN"),

		OIDCClientID:     os.Getenv("BATTLESTATION_OIDC_CLIENT_ID"),
		OIDCScopes:       envOr("BATTLESTATION_OIDC_SCOPES", "openid profile email"),
		OIDCRolesClaim:   envOr("BATTLESTATION_OIDC_ROLES_CLAIM", "roles"),
		DevApproverToken: os.Getenv("BATTLESTATION_DEV_APPROVER_TOKEN"),

		DriftWebhookURL:    os.Getenv("BATTLESTATION_DRIFT_WEBHOOK_URL"),
		DiscoveryScheduler: envOr("BATTLESTATION_DISCOVERY_SCHEDULER", "on") != "off",

		PagerDutyWebhookSecret: os.Getenv("BATTLESTATION_PAGERDUTY_WEBHOOK_SECRET"),
		IncidentWebhookSecret:  os.Getenv("BATTLESTATION_INCIDENT_WEBHOOK_SECRET"),
	}
	for name, secret := range map[string]string{
		"BATTLESTATION_PAGERDUTY_WEBHOOK_SECRET": cfg.PagerDutyWebhookSecret,
		"BATTLESTATION_INCIDENT_WEBHOOK_SECRET":  cfg.IncidentWebhookSecret,
	} {
		if secret != "" && len(secret) < minWebhookSecretLength {
			return Server{}, fmt.Errorf("%s must be at least %d characters", name, minWebhookSecretLength)
		}
	}
	if cfg.DriftWebhookURL != "" {
		if u, err := url.Parse(cfg.DriftWebhookURL); err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return Server{}, errors.New("BATTLESTATION_DRIFT_WEBHOOK_URL must be an http or https URL")
		}
	}
	if cfg.OIDCRoleMap, err = parseRoleMap(os.Getenv("BATTLESTATION_OIDC_ROLE_MAP")); err != nil {
		return Server{}, err
	}

	switch cfg.AuthMode {
	case AuthModeOIDC:
		if cfg.OIDCIssuer == "" || cfg.OIDCAudience == "" {
			return Server{}, errors.New("BATTLESTATION_OIDC_ISSUER and BATTLESTATION_OIDC_AUDIENCE are required when auth mode is oidc")
		}
	case AuthModeDevToken:
		if len(cfg.DevToken) < minDevTokenLength {
			return Server{}, fmt.Errorf("BATTLESTATION_DEV_TOKEN must be at least %d characters when auth mode is dev-token", minDevTokenLength)
		}
		if cfg.DevApproverToken != "" && len(cfg.DevApproverToken) < minDevTokenLength {
			return Server{}, fmt.Errorf("BATTLESTATION_DEV_APPROVER_TOKEN must be at least %d characters", minDevTokenLength)
		}
	default:
		return Server{}, fmt.Errorf("BATTLESTATION_AUTH_MODE %q is not one of %s, %s", cfg.AuthMode, AuthModeOIDC, AuthModeDevToken)
	}
	return cfg, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

var validRoles = map[string]struct{}{"viewer": {}, "editor": {}, "approver": {}}

// parseRoleMap reads "claim-value=role,claim-value=role". Several claim
// values may map to the same role.
func parseRoleMap(raw string) (map[string]string, error) {
	out := map[string]string{}
	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		value, role, ok := strings.Cut(pair, "=")
		value, role = strings.TrimSpace(value), strings.TrimSpace(role)
		if _, known := validRoles[role]; !ok || value == "" || !known {
			return nil, fmt.Errorf("BATTLESTATION_OIDC_ROLE_MAP entry %q must be <claim value>=viewer|editor|approver", pair)
		}
		out[value] = role
	}
	return out, nil
}
