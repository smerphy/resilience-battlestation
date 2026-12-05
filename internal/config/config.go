// Package config reads process configuration from the environment.
package config

import (
	"errors"
	"fmt"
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
	DevToken     string
}

const minDevTokenLength = 32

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
