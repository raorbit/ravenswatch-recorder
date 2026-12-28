package store

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var ctx = context.Background()

func quietLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// openUnmigrated opens a store on a fresh file and closes it before the temp dir is removed.
func openUnmigrated(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path, quietLog())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func openMigratedForTest(t *testing.T) *Store {
	t.Helper()
	s := openUnmigrated(t, filepath.Join(t.TempDir(), "test.sqlite"))
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return s
}

func exec(t *testing.T, db *sql.DB, query string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, query); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func queryInt(t *testing.T, db *sql.DB, query string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, query).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return n
}

func rows(t *testing.T, db *sql.DB, query string) [][]any {
	t.Helper()
	result, err := db.QueryContext(ctx, query)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	defer result.Close()
	columns, err := result.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out [][]any
	for result.Next() {
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := result.Scan(targets...); err != nil {
			t.Fatal(err)
		}
		out = append(out, values)
	}
	if err := result.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func backups(t *testing.T, dir string, contains string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".bak") && strings.Contains(entry.Name(), contains) {
			out = append(out, filepath.Join(dir, entry.Name()))
		}
	}
	return out
}

// withOneMore is the shipped scripts and a next one, for what only shows on a database that is behind.
func withOneMore() []script {
	next := LatestVersion + 1
	return append(shippedScripts(), script{fmt.Sprintf("V%d__next.sql", next), fmt.Sprintf(`
CREATE TABLE next_version (id INTEGER PRIMARY KEY);
PRAGMA user_version = %d;
`, next)})
}

// The backup taken before a migration must include what is still only in the WAL, or a rollback to
// it would lose the most recent commits.
func TestPreMigrationBackupIncludesCommittedWalPages(t *testing.T) {
	dir := t.TempDir()
	s := openUnmigrated(t, filepath.Join(dir, "test.sqlite"))
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	exec(t, s.writer, "CREATE TABLE backup_probe (id INTEGER PRIMARY KEY, name TEXT NOT NULL)")
	exec(t, s.writer, "INSERT INTO backup_probe (name) VALUES ('before')")

	if err := s.migrateTo(ctx, LatestVersion+1, withOneMore()); err != nil {
		t.Fatal(err)
	}

	// Only the last one: staging the fresh file may or may not leave a v0 one.
	found := backups(t, dir, fmt.Sprintf(".v%d.", LatestVersion))
	if len(found) != 1 {
		t.Fatalf("backups = %v, want one", found)
	}
	backup, err := sql.Open(driverName, found[0])
	if err != nil {
		t.Fatal(err)
	}
	defer backup.Close()
	var name string
	if err := backup.QueryRowContext(ctx, "SELECT name FROM backup_probe WHERE id = 1").Scan(&name); err != nil {
		t.Fatalf("read the backup: %v", err)
	}
	if name != "before" {
		t.Fatalf("name = %q, want before", name)
	}
}

// Every script runs with foreign_keys off, because a table rebuild's DROP TABLE would otherwise
// cascade-delete every child row. The pragma lives on the connection and the writer handle has only
// one, so it has to be switched back on before the handle goes back to normal use.
func TestForeignKeysAreEnforcedAgainAfterMigrating(t *testing.T) {
	s := openMigratedForTest(t)

	if got := s.writer.Stats().OpenConnections; got != 1 {
		t.Fatalf("writer connections = %d, want the one the migrator used", got)
	}
	if got := queryInt(t, s.writer, "PRAGMA foreign_keys"); got != 1 {
		t.Fatalf("foreign_keys = %d, want 1", got)
	}
	_, err := s.writer.ExecContext(ctx, "INSERT INTO markers (match_id, type, video_offset_s) VALUES (999, 'death', 1.0)")
	if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatalf("insert with a dangling match: err = %v, want a FOREIGN KEY failure", err)
	}
}

var (
	testParentChild = script{"V1__parent_child.sql", `
-- A parent/child pair with a cascading FK.
CREATE TABLE parent (id INTEGER PRIMARY KEY);
CREATE TABLE child (
  id        INTEGER PRIMARY KEY,
  parent_id INTEGER NOT NULL REFERENCES parent(id) ON DELETE CASCADE
);
INSERT INTO parent (id) VALUES (1);
INSERT INTO child (id, parent_id) VALUES (10, 1);
PRAGMA user_version = 1;
`}

	// A buggy script: with foreign_keys off this delete leaves child 10 dangling, which is exactly
	// what the runner's foreign_key_check has to catch and roll back.
	testOrphanAChild = script{"V2__orphan_a_child.sql", `
DELETE FROM parent WHERE id = 1;
PRAGMA user_version = 2;
`}
)

// A script that leaves a new violation behind must roll back whole, and the failure path is exactly
// where a leak of foreign_keys=off would hide.
func TestFailingMigrationRollsBackAndStillReenablesForeignKeys(t *testing.T) {
	s := openUnmigrated(t, filepath.Join(t.TempDir(), "test.sqlite"))
	scripts := []script{testParentChild, testOrphanAChild}
	if err := s.migrateTo(ctx, 1, scripts); err != nil {
		t.Fatal(err)
	}

	err := s.migrateTo(ctx, len(scripts), scripts)
	if err == nil || !strings.Contains(err.Error(), "foreign_key_check") || !strings.Contains(err.Error(), "child rowid 10") {
		t.Fatalf("err = %v, want a foreign_key_check failure naming child rowid 10", err)
	}

	if s.schemaReady(len(scripts)) {
		t.Error("the store reports ready after a failed migration")
	}
	if got := queryInt(t, s.writer, "PRAGMA foreign_keys"); got != 1 {
		t.Errorf("foreign_keys = %d, want 1", got)
	}
	if got := queryInt(t, s.writer, "PRAGMA user_version"); got != 1 {
		t.Errorf("user_version = %d, want the failed script's stamp rolled back", got)
	}
	if got := queryInt(t, s.writer, "SELECT COUNT(*) FROM parent WHERE id = 1"); got != 1 {
		t.Errorf("parent rows = %d, want the orphaning delete rolled back", got)
	}
}

// An orphan that predates the migration (inserted through a sqlite3 session with foreign keys off)
// is not the migration's doing. Failing on it would keep the core from starting at all.
func TestPreexistingOrphanDoesNotBlockTheMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.sqlite")
	s := openUnmigrated(t, path)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	exec(t, raw, "PRAGMA foreign_keys = OFF")
	exec(t, raw, "INSERT INTO markers (match_id, type, video_offset_s) VALUES (999, 'death', 1.0)")

	if err := s.migrateTo(ctx, LatestVersion+1, withOneMore()); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if !s.Ready() {
		t.Error("the store isn't ready")
	}
	if got := queryInt(t, s.writer, "PRAGMA foreign_keys"); got != 1 {
		t.Errorf("foreign_keys = %d, want 1", got)
	}
	if got := queryInt(t, s.writer, "PRAGMA user_version"); got != LatestVersion+1 {
		t.Errorf("user_version = %d, want %d", got, LatestVersion+1)
	}
	if got := queryInt(t, s.writer, "SELECT COUNT(*) FROM markers WHERE match_id = 999"); got != 1 {
		t.Errorf("orphan rows = %d, want the old orphan left as found", got)
	}
}

type schemaSnapshot struct {
	matchColumns, matches, markers, pauses, clips [][]any
}

func snapshotSchema(t *testing.T, db *sql.DB) schemaSnapshot {
	t.Helper()
	return schemaSnapshot{
		matchColumns: rows(t, db, "PRAGMA table_info(matches)"),
		matches:      rows(t, db, "SELECT * FROM matches ORDER BY id"),
		markers:      rows(t, db, "SELECT * FROM markers ORDER BY id"),
		pauses:       rows(t, db, "SELECT * FROM pauses ORDER BY id"),
		clips:        rows(t, db, "SELECT * FROM clips ORDER BY id"),
	}
}

// Reopening a current database applies nothing and backs nothing up.
func TestCurrentDatabaseOpensUntouched(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.sqlite")
	s := openUnmigrated(t, path)
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	seed := "INSERT INTO matches (id, created_at) VALUES (1, 1)"
	exec(t, s.writer, seed)
	before := snapshotSchema(t, s.writer)
	already := len(backups(t, dir, ""))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := openUnmigrated(t, path)
	if err := reopened.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	if got := len(backups(t, dir, "")); got != already {
		t.Errorf("backups = %d, want %d: a current database must not be backed up again", got, already)
	}
	if !reflect.DeepEqual(snapshotSchema(t, reopened.writer), before) {
		t.Error("reopening a current database changed it")
	}
	if !reopened.Ready() {
		t.Error("the store isn't ready")
	}
}

func TestSplitStatementsIgnoresCommentsAndKeepsMultiLineStatements(t *testing.T) {
	got := splitStatements("-- a comment\r\nCREATE TABLE a (\n  id INTEGER -- trailing\n);\n\nPRAGMA user_version = 1;\nDROP TABLE b")
	want := []string{"CREATE TABLE a (\n  id INTEGER -- trailing\n)", "PRAGMA user_version = 1", "DROP TABLE b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
