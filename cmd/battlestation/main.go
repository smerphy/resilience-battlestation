// Command battlestation runs the resilience-battlestation service and its
// operational subcommands.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/smerphy/resilience-battlestation/db"
	"github.com/smerphy/resilience-battlestation/internal/auth"
	"github.com/smerphy/resilience-battlestation/internal/config"
	"github.com/smerphy/resilience-battlestation/internal/httpapi"
	"github.com/smerphy/resilience-battlestation/internal/importer"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

const usage = `usage: battlestation <command> [flags]

commands:
  migrate          apply pending database migrations
  tenant-create    create a tenant and print its id
  import           load a YAML document or CSV files into a tenant's graph
  serve            run the HTTP API

Run "battlestation <command> -h" for flags. Configuration comes from
BATTLESTATION_* environment variables; see README.md.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return flag.ErrHelp
	}
	switch args[0] {
	case "migrate":
		return runMigrate(ctx, args[1:], stdout, stderr)
	case "tenant-create":
		return runTenantCreate(ctx, args[1:], stdout, stderr)
	case "import":
		return runImport(ctx, args[1:], stdout, stderr)
	case "serve":
		return runServe(ctx, args[1:], stderr)
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return nil
	default:
		fmt.Fprint(stderr, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("battlestation "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func runMigrate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("migrate", stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.LoadDatabase()
	if err != nil {
		return err
	}
	applied, err := store.Migrate(ctx, cfg.URL, db.Migrations, "migrations")
	for _, name := range applied {
		fmt.Fprintln(stdout, "applied", name)
	}
	if err != nil {
		return err
	}
	if len(applied) == 0 {
		fmt.Fprintln(stdout, "up to date")
	}
	return nil
}

func runTenantCreate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("tenant-create", stderr)
	slug := fs.String("slug", "", "short unique identifier, lowercase letters, digits and hyphens (required)")
	name := fs.String("name", "", "display name (required)")
	idFlag := fs.String("id", "", "tenant UUID; generated when omitted")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *slug == "" || *name == "" {
		return errors.New("-slug and -name are required")
	}
	tenant := store.Tenant{Slug: *slug, Name: *name}
	if *idFlag != "" {
		id, err := uuid.Parse(*idFlag)
		if err != nil || id == uuid.Nil {
			return fmt.Errorf("-id %q is not a valid UUID", *idFlag)
		}
		tenant.ID = id
	}

	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	created, err := st.CreateTenant(ctx, tenant)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, created.ID)
	return nil
}

func runImport(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("import", stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: battlestation import [flags] [document.yaml]")
		fmt.Fprintln(stderr, "       battlestation import [flags] -source NAME -entities-csv FILE [-relationships-csv FILE]")
		fs.PrintDefaults()
	}
	tenantFlag := fs.String("tenant", "", "tenant UUID (default $BATTLESTATION_TENANT_ID)")
	actor := fs.String("actor", defaultActor(), "who is running the import, recorded in the audit log")
	source := fs.String("source", "", "source name for CSV imports")
	entitiesCSV := fs.String("entities-csv", "", "CSV file of entities")
	relationshipsCSV := fs.String("relationships-csv", "", "CSV file of relationships")
	if err := fs.Parse(args); err != nil {
		return err
	}

	doc, err := loadDocument(fs.Args(), *source, *entitiesCSV, *relationshipsCSV)
	if err != nil {
		return err
	}
	tenantID, err := config.ParseTenantID(*tenantFlag)
	if err != nil {
		return err
	}

	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	if _, err := st.GetTenant(ctx, tenantID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("tenant %s does not exist", tenantID)
		}
		return err
	}

	result, err := importer.Apply(ctx, st, tenantID, *actor, doc)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(result)
}

func loadDocument(positional []string, source, entitiesCSV, relationshipsCSV string) (*importer.Document, error) {
	csvMode := entitiesCSV != "" || relationshipsCSV != ""
	switch {
	case csvMode && len(positional) > 0:
		return nil, errors.New("pass either a YAML document or CSV flags, not both")
	case csvMode:
		if source == "" {
			return nil, errors.New("-source is required for CSV imports")
		}
		var entities, relationships io.Reader
		for _, input := range []struct {
			path string
			dst  *io.Reader
		}{{entitiesCSV, &entities}, {relationshipsCSV, &relationships}} {
			if input.path == "" {
				continue
			}
			f, err := os.Open(input.path)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			*input.dst = f
		}
		return importer.LoadCSV(source, entities, relationships)
	case len(positional) == 1:
		if source != "" {
			return nil, errors.New("-source applies to CSV imports; a YAML document names its own source")
		}
		f, err := os.Open(positional[0])
		if err != nil {
			return nil, err
		}
		defer f.Close()
		doc, err := importer.LoadYAML(f)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", positional[0], err)
		}
		return doc, nil
	default:
		return nil, errors.New("pass exactly one YAML document, or CSV flags")
	}
}

func runServe(ctx context.Context, args []string, stderr io.Writer) error {
	fs := newFlagSet("serve", stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.LoadServer()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(stderr, nil))

	st, err := store.Open(ctx, cfg.Database.URL)
	if err != nil {
		return err
	}
	defer st.Close()

	tenant, err := st.GetTenant(ctx, cfg.TenantID)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("tenant %s does not exist; run tenant-create first", cfg.TenantID)
	}
	if err != nil {
		return err
	}

	var authenticator auth.Authenticator
	switch cfg.AuthMode {
	case config.AuthModeOIDC:
		discoverCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		authenticator, err = auth.NewOIDC(discoverCtx, auth.OIDCConfig{
			Issuer: cfg.OIDCIssuer, Audience: cfg.OIDCAudience,
			RolesClaim: cfg.OIDCRolesClaim, RoleMap: cfg.OIDCRoleMap,
		})
		cancel()
		if err != nil {
			return err
		}
	case config.AuthModeDevToken:
		log.Warn("auth mode dev-token is for local development only; use oidc in any shared environment")
		authenticator = auth.NewDevTokens(cfg.DevToken, cfg.DevApproverToken)
	}

	ui := httpapi.UIConfig{AuthMode: cfg.AuthMode}
	if cfg.AuthMode == config.AuthModeOIDC {
		ui.OIDCIssuer, ui.OIDCClientID, ui.OIDCScopes = cfg.OIDCIssuer, cfg.OIDCClientID, cfg.OIDCScopes
	}

	server := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           httpapi.New(st, cfg.TenantID, authenticator, ui, log).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- server.ListenAndServe() }()
	log.Info("listening", "addr", cfg.ListenAddr, "tenant", tenant.Slug, "auth_mode", cfg.AuthMode)

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

func openStore(ctx context.Context) (*store.Store, error) {
	cfg, err := config.LoadDatabase()
	if err != nil {
		return nil, err
	}
	return store.Open(ctx, cfg.URL)
}

func defaultActor() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return "cli:" + u.Username
	}
	return "cli:unknown"
}
