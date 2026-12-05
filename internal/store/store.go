// Package store owns the PostgreSQL connection pool and all read queries.
// Every tenant-owned read or write goes through InTenantTx, which is what
// activates row-level security for that tenant.
package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned when a requested row does not exist for the tenant.
var ErrNotFound = errors.New("not found")

// Store wraps a connection pool.
type Store struct {
	pool *pgxpool.Pool
}

// Open connects to the database and verifies the connection.
func Open(ctx context.Context, databaseURL string) (*Store, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Close releases all pooled connections.
func (s *Store) Close() { s.pool.Close() }

// Ping checks database reachability.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// InTenantTx runs fn in a transaction scoped to one tenant. The tenant setting
// is transaction-local, so it cannot leak to another request through the pool.
func (s *Store) InTenantTx(ctx context.Context, tenantID uuid.UUID, fn func(tx pgx.Tx) error) error {
	if tenantID == uuid.Nil {
		return errors.New("tenant id is required")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `select set_config('app.tenant_id', $1, true)`, tenantID.String()); err != nil {
		return fmt.Errorf("set tenant: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// Tenant identifies one firm.
type Tenant struct {
	ID   uuid.UUID
	Slug string
	Name string
}

// ErrTenantExists is returned when the slug or ID is already taken.
var ErrTenantExists = errors.New("tenant already exists")

// CreateTenant inserts a tenant. A zero ID is replaced with a random one.
func (s *Store) CreateTenant(ctx context.Context, t Tenant) (Tenant, error) {
	if t.ID == uuid.Nil {
		t.ID = uuid.New()
	}
	err := s.InTenantTx(ctx, t.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `insert into tenant (id, slug, name) values ($1, $2, $3)`, t.ID.String(), t.Slug, t.Name)
		return err
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return Tenant{}, ErrTenantExists
	}
	if err != nil {
		return Tenant{}, fmt.Errorf("create tenant: %w", err)
	}
	return t, nil
}

// GetTenant returns the tenant, or ErrNotFound.
func (s *Store) GetTenant(ctx context.Context, id uuid.UUID) (Tenant, error) {
	t := Tenant{ID: id}
	err := s.InTenantTx(ctx, id, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `select slug, name from tenant where id = $1`, id.String()).Scan(&t.Slug, &t.Name)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Tenant{}, ErrNotFound
	}
	if err != nil {
		return Tenant{}, fmt.Errorf("get tenant: %w", err)
	}
	return t, nil
}
