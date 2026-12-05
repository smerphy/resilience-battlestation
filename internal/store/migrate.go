package store

import (
	"context"
	"fmt"
	"io/fs"
	"regexp"
	"sort"

	"github.com/jackc/pgx/v5"
)

var migrationName = regexp.MustCompile(`^[0-9]{4}_[a-z0-9_]+\.sql$`)

// Arbitrary constant identifying this application's migration lock.
const migrationLockKey = 7254018830215

// Migrate applies every migration under dir in fsys that has not been applied,
// in filename order, each in its own transaction. It returns the names applied.
// Concurrent callers are serialised with an advisory lock.
func Migrate(ctx context.Context, databaseURL string, fsys fs.FS, dir string) ([]string, error) {
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	defer conn.Close(context.WithoutCancel(ctx))

	if _, err := conn.Exec(ctx, `select pg_advisory_lock($1)`, int64(migrationLockKey)); err != nil {
		return nil, fmt.Errorf("acquire migration lock: %w", err)
	}

	if _, err := conn.Exec(ctx, `
		create table if not exists schema_migration (
			version    text primary key,
			applied_at timestamptz not null default now()
		)`); err != nil {
		return nil, fmt.Errorf("create schema_migration: %w", err)
	}

	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if !migrationName.MatchString(e.Name()) {
			return nil, fmt.Errorf("migration %q does not match NNNN_name.sql", e.Name())
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)

	rows, err := conn.Query(ctx, `select version from schema_migration`)
	if err != nil {
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}
	done, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}
	applied := make(map[string]struct{}, len(done))
	for _, v := range done {
		applied[v] = struct{}{}
	}

	var ran []string
	for _, name := range names {
		if _, ok := applied[name]; ok {
			continue
		}
		body, err := fs.ReadFile(fsys, dir+"/"+name)
		if err != nil {
			return ran, fmt.Errorf("read %s: %w", name, err)
		}
		// Simple protocol: the file holds many statements. The name is
		// validated above, so it is safe to inline.
		script := "begin;\n" + string(body) + "\n;insert into schema_migration (version) values ('" + name + "');\ncommit;"
		if _, err := conn.PgConn().Exec(ctx, script).ReadAll(); err != nil {
			_, _ = conn.PgConn().Exec(context.WithoutCancel(ctx), "rollback").ReadAll()
			return ran, fmt.Errorf("apply %s: %w", name, err)
		}
		ran = append(ran, name)
	}
	return ran, nil
}
