package discovery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/smerphy/resilience-battlestation/internal/store"
)

// Connector modes.
const (
	ModeReview = "review"
	ModeAuto   = "auto"
)

const (
	// runTimeout bounds one run, fetch and reconciliation together.
	runTimeout = 30 * time.Minute
	// staleRunAfter is when a run still marked running is taken to have died
	// with its process.
	staleRunAfter = 2 * runTimeout
	minInterval   = 5 * time.Minute
)

// ErrAlreadyRunning means another run of the connector is in progress.
var ErrAlreadyRunning = fmt.Errorf("%w: this connector is already running", store.ErrConflict)

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// Definition is a configured connector.
type Definition struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Mode string `json:"mode"`
	// Config holds non-secret settings. SecretRef says where the credential is.
	Config    json.RawMessage `json:"config"`
	SecretRef string          `json:"secret_ref,omitempty"`
	Enabled   bool            `json:"enabled"`
	// IntervalSeconds is how often the server runs the connector; nil means
	// only on demand.
	IntervalSeconds *float64 `json:"interval_seconds,omitempty"`
}

// Run is one execution of a connector.
type Run struct {
	ID         string     `json:"id"`
	Status     string     `json:"status"`
	StartedAt  time.Time  `json:"started_at"`
	StartedBy  string     `json:"started_by"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Error      string     `json:"error,omitempty"`
	Stats      RunStats   `json:"stats"`
}

// Status is a connector with its latest run and open drift.
type Status struct {
	Definition
	LastRun   *Run `json:"last_run"`
	OpenDrift int  `json:"open_drift"`
}

// Item is a drift item as stored.
type Item struct {
	ID             string     `json:"id"`
	ConnectorID    string     `json:"connector_id"`
	ConnectorName  string     `json:"connector_name"`
	Type           string     `json:"type"`
	SubjectKey     string     `json:"subject_key"`
	EntityID       *string    `json:"entity_id,omitempty"`
	RelationshipID *string    `json:"relationship_id,omitempty"`
	Detail         Detail     `json:"detail"`
	Status         string     `json:"status"`
	DetectedAt     time.Time  `json:"detected_at"`
	ResolvedAt     *time.Time `json:"resolved_at,omitempty"`
	ResolvedBy     *string    `json:"resolved_by,omitempty"`
	Note           *string    `json:"note,omitempty"`
}

// AcceptOptions says how to apply a drift item where there is a choice.
type AcceptOptions struct {
	// EntityID is the existing entity an entity_match is linked to.
	EntityID string
	// CreateNew records an entity_match as a new entity instead.
	CreateNew bool
	Note      string
}

// Service runs connectors and manages drift for one tenant.
type Service struct {
	Store    *store.Store
	TenantID uuid.UUID
	Log      *slog.Logger
	// WebhookURL, when set, is told when a run opens drift items.
	WebhookURL string
	// Build constructs connectors; tests replace it.
	Build func(kind string, config json.RawMessage, secretRef string) (Connector, error)
}

// NewService returns a service that uses the real connectors.
func NewService(st *store.Store, tenantID uuid.UUID, log *slog.Logger, webhookURL string) *Service {
	return &Service{Store: st, TenantID: tenantID, Log: log, WebhookURL: webhookURL, Build: Build}
}

func (s *Service) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return s.Store.InTenantTx(ctx, s.TenantID, fn)
}

// ApplyDefinitions creates or updates connectors by name. A connector absent
// from defs is left alone; disable one by setting enabled to false.
func (s *Service) ApplyDefinitions(ctx context.Context, actor string, defs []Definition) error {
	seen := map[string]bool{}
	for i := range defs {
		d := &defs[i]
		if d.Mode == "" {
			d.Mode = ModeReview
		}
		if len(d.Config) == 0 {
			d.Config = json.RawMessage(`{}`)
		}
		switch {
		case !namePattern.MatchString(d.Name):
			return fmt.Errorf("%w: connector name %q must match %s", store.ErrInvalid, d.Name, namePattern)
		case seen[d.Name]:
			return fmt.Errorf("%w: connector %s is defined twice", store.ErrInvalid, d.Name)
		case d.Mode != ModeReview && d.Mode != ModeAuto:
			return fmt.Errorf("%w: connector %s: mode must be review or auto", store.ErrInvalid, d.Name)
		case d.IntervalSeconds != nil && *d.IntervalSeconds < minInterval.Seconds():
			return fmt.Errorf("%w: connector %s: interval must be at least %s", store.ErrInvalid, d.Name, minInterval)
		}
		seen[d.Name] = true
		// Check the settings now, without reading the credential: it may only
		// exist where the server runs.
		if d.SecretRef != "" {
			if scheme, location, ok := strings.Cut(d.SecretRef, ":"); !ok || location == "" || (scheme != "env" && scheme != "file") {
				return fmt.Errorf("%w: connector %s: secret_ref must be env:NAME or file:/path", store.ErrInvalid, d.Name)
			}
			if d.Kind == KindAWSConfig {
				return fmt.Errorf("%w: connector %s: aws_config takes no secret_ref", store.ErrInvalid, d.Name)
			}
		}
		if _, err := Build(d.Kind, d.Config, ""); err != nil {
			return fmt.Errorf("%w: connector %s: %v", store.ErrInvalid, d.Name, err)
		}
	}

	return s.inTx(ctx, func(tx pgx.Tx) error {
		for _, d := range defs {
			var id, kind string
			err := tx.QueryRow(ctx, `
				insert into connector (tenant_id, kind, name, config, secret_ref, enabled, mode, run_interval)
				values ($1, $2, $3, $4::jsonb, nullif($5, ''), $6, $7, make_interval(secs => $8::float8))
				on conflict (tenant_id, name) do update
				  set config = excluded.config, secret_ref = excluded.secret_ref, enabled = excluded.enabled,
				      mode = excluded.mode, run_interval = excluded.run_interval
				returning id::text, kind`,
				s.TenantID.String(), d.Kind, d.Name, string(d.Config), d.SecretRef, d.Enabled, d.Mode, d.IntervalSeconds).Scan(&id, &kind)
			if err != nil {
				return fmt.Errorf("save connector %s: %w", d.Name, err)
			}
			if kind != d.Kind {
				return fmt.Errorf("%w: %s already exists as a %s connector; its kind cannot change", store.ErrInvalid, d.Name, kind)
			}
			if err := store.Audit(ctx, tx, s.TenantID, actor, "connector.configure", "connector", id, map[string]any{
				"name": d.Name, "kind": d.Kind, "mode": d.Mode, "enabled": d.Enabled,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

const definitionColumns = `c.id::text, c.name, c.kind, c.mode, c.config, coalesce(c.secret_ref, ''), c.enabled,
	extract(epoch from c.run_interval)::float8`

func scanDefinition(row pgx.Row, extra ...any) (Definition, error) {
	var d Definition
	var config []byte
	dest := append([]any{&d.ID, &d.Name, &d.Kind, &d.Mode, &config, &d.SecretRef, &d.Enabled, &d.IntervalSeconds}, extra...)
	if err := row.Scan(dest...); err != nil {
		return d, err
	}
	d.Config = json.RawMessage(config)
	return d, nil
}

// List returns the discovery connectors with their latest run. Import
// sources are not connectors in this sense and are left out.
func (s *Service) List(ctx context.Context) ([]Status, error) {
	statuses := []Status{}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select `+definitionColumns+`,
			       (select count(*) from drift_item d where d.connector_id = c.id and d.status = 'open'),
			       r.id::text, r.status::text, r.started_at, r.started_by, r.finished_at, coalesce(r.error, ''), r.stats
			from connector c
			left join lateral (
				select * from connector_run r where r.connector_id = c.id order by started_at desc limit 1
			) r on true
			where c.kind <> 'import'
			order by c.name`)
		if err != nil {
			return fmt.Errorf("list connectors: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var st Status
			var runID, runStatus, startedBy, runError *string
			var startedAt, finishedAt *time.Time
			var stats []byte
			def, err := scanDefinition(rows, &st.OpenDrift, &runID, &runStatus, &startedAt, &startedBy, &finishedAt, &runError, &stats)
			if err != nil {
				return fmt.Errorf("read connector: %w", err)
			}
			st.Definition = def
			if runID != nil {
				run := Run{ID: *runID, Status: *runStatus, StartedAt: *startedAt, StartedBy: *startedBy, FinishedAt: finishedAt, Error: *runError}
				if err := json.Unmarshal(stats, &run.Stats); err != nil {
					return fmt.Errorf("decode run stats: %w", err)
				}
				st.LastRun = &run
			}
			statuses = append(statuses, st)
		}
		return rows.Err()
	})
	return statuses, err
}

// RunByName runs the named connector.
func (s *Service) RunByName(ctx context.Context, name, actor string) (Run, error) {
	var id string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `select id::text from connector where name = $1 and kind <> 'import'`, name).Scan(&id)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, fmt.Errorf("%w: no connector named %s", store.ErrNotFound, name)
	}
	if err != nil {
		return Run{}, fmt.Errorf("find connector: %w", err)
	}
	return s.Run(ctx, id, actor)
}

// Run executes one connector and waits for it: fetch, record, reconcile. A
// failed fetch or reconciliation is recorded on the run and changes nothing
// else.
func (s *Service) Run(ctx context.Context, connectorID, actor string) (Run, error) {
	_, finish, err := s.Start(ctx, connectorID, actor)
	if err != nil {
		return Run{}, err
	}
	return finish(ctx)
}

// Start claims a run of the connector and returns it with the function that
// carries it out. It fails with ErrAlreadyRunning when one is in progress.
func (s *Service) Start(ctx context.Context, connectorID, actor string) (Run, func(context.Context) (Run, error), error) {
	var def Definition
	run := Run{StartedBy: actor}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		def, err = scanDefinition(tx.QueryRow(ctx, `
			select `+definitionColumns+` from connector c where c.id = $1 and c.kind <> 'import'`, connectorID))
		if errors.Is(err, pgx.ErrNoRows) {
			return store.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load connector: %w", err)
		}
		if !def.Enabled {
			return fmt.Errorf("%w: connector %s is disabled", store.ErrConflict, def.Name)
		}
		// A run whose process died would otherwise block the connector for good.
		if _, err := tx.Exec(ctx, `
			update connector_run set status = 'failed', finished_at = now(), error = 'The run did not finish.'
			where connector_id = $1 and status = 'running' and started_at < now() - make_interval(secs => $2::float8)`,
			connectorID, staleRunAfter.Seconds()); err != nil {
			return fmt.Errorf("expire stale run: %w", err)
		}
		err = tx.QueryRow(ctx, `
			insert into connector_run (tenant_id, connector_id, started_by) values ($1, $2, $3)
			returning id::text, status::text, started_at`, s.TenantID.String(), connectorID, actor).
			Scan(&run.ID, &run.Status, &run.StartedAt)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrAlreadyRunning
		}
		return err
	})
	if err != nil {
		return Run{}, nil, err
	}
	return run, func(ctx context.Context) (Run, error) { return s.finish(ctx, def, run, actor) }, nil
}

func (s *Service) finish(ctx context.Context, def Definition, run Run, actor string) (Run, error) {
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()

	stats, runErr := s.execute(ctx, def)
	run.Stats = stats

	// Record the outcome even if the run's own context has expired.
	finishCtx, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancelFinish()
	run.Status = "succeeded"
	if runErr != nil {
		run.Status, run.Error = "failed", truncate(runErr.Error(), 2000)
	}
	statsJSON, _ := json.Marshal(stats)
	err := s.inTx(finishCtx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(finishCtx, `
			update connector_run set status = $2::connector_run_status, finished_at = now(), error = nullif($3, ''), stats = $4::jsonb
			where id = $1 returning finished_at`, run.ID, run.Status, run.Error, string(statsJSON)).Scan(&run.FinishedAt); err != nil {
			return fmt.Errorf("finish run: %w", err)
		}
		return store.Audit(finishCtx, tx, s.TenantID, actor, "connector.run", "connector", def.ID, map[string]any{
			"name": def.Name, "run_id": run.ID, "status": run.Status, "stats": stats,
		})
	})
	if err != nil {
		return run, err
	}
	if runErr != nil {
		s.Log.Warn("connector run failed", "connector", def.Name, "error", runErr)
		return run, nil
	}
	s.Log.Info("connector run finished", "connector", def.Name, "drift_opened", stats.DriftOpened,
		"auto_applied", stats.AutoApplied, "drift_open", stats.DriftOpen)
	if stats.DriftOpened-stats.AutoApplied > 0 {
		s.notify(finishCtx, def, run)
	}
	return run, nil
}

func (s *Service) execute(ctx context.Context, def Definition) (RunStats, error) {
	connector, err := s.Build(def.Kind, def.Config, def.SecretRef)
	if err != nil {
		return RunStats{}, err
	}
	snap, err := connector.Discover(ctx)
	if err != nil {
		return RunStats{}, err
	}
	if err := snap.normalise(); err != nil {
		return RunStats{}, err
	}
	var stats RunStats
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		r := reconciler{def: def, graphWriter: graphWriter{
			ctx: ctx, tx: tx, tenantID: s.TenantID.String(), connectorID: def.ID, actor: "connector:" + def.Name,
		}}
		err := r.reconcile(snap)
		stats = r.stats
		return err
	})
	if err != nil {
		// The transaction rolled back, so only the counts of what was read hold.
		return RunStats{EntitiesObserved: len(snap.Entities), RelationshipsObserved: len(snap.Relationships)}, err
	}
	return stats, nil
}

// RunDue runs every enabled connector whose interval has passed. It is safe
// to call from several server instances at once.
func (s *Service) RunDue(ctx context.Context) {
	var due []string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select c.id::text from connector c
			where c.enabled and c.kind <> 'import' and c.run_interval is not null
			  and not exists (
			    select from connector_run r
			    where r.connector_id = c.id and r.started_at > now() - c.run_interval)
			order by c.name`)
		if err != nil {
			return err
		}
		due, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		s.Log.Error("list due connectors", "error", err)
		return
	}
	for _, id := range due {
		if ctx.Err() != nil {
			return
		}
		if _, err := s.Run(ctx, id, "scheduler"); err != nil && !errors.Is(err, ErrAlreadyRunning) {
			s.Log.Error("scheduled connector run", "connector_id", id, "error", err)
		}
	}
}

// Schedule calls RunDue every minute until ctx is cancelled.
func (s *Service) Schedule(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		s.RunDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// notify tells the configured webhook that a run opened drift for review. It
// sends counts only: names stay inside the application.
func (s *Service) notify(ctx context.Context, def Definition, run Run) {
	if s.WebhookURL == "" {
		return
	}
	body, _ := json.Marshal(map[string]any{
		"event": "drift.detected", "connector": def.Name, "run_id": run.ID,
		"drift_opened": run.Stats.DriftOpened - run.Stats.AutoApplied, "drift_open": run.Stats.DriftOpen,
		"text": fmt.Sprintf("Resilience Battlestation: connector %s found %d new differences to review (%d open).",
			def.Name, run.Stats.DriftOpened-run.Stats.AutoApplied, run.Stats.DriftOpen),
	})
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.WebhookURL, bytes.NewReader(body))
	if err != nil {
		s.Log.Warn("drift webhook", "error", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.Log.Warn("drift webhook", "error", err)
		return
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		s.Log.Warn("drift webhook", "status", resp.StatusCode)
	}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
