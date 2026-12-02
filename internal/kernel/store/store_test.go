package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	schemafs "github.com/imohiyoko/herdrorchestrator/taskboard/schema"
)

func open(t *testing.T, path, sess string, opt *Options) *DB {
	t.Helper()
	db, err := Open(path, sess, opt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestFreshDBIsAtLatest(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "sub", "tasks.db"), "s1", nil)
	v, err := db.UserVersion()
	if err != nil || v != Latest() || v == 0 {
		t.Fatalf("user_version = %d, %v; want %d", v, err, Latest())
	}
	if jm, _ := db.JournalMode(); jm != "wal" {
		t.Errorf("journal_mode = %q, want wal", jm)
	}
}

func TestUpToDateDBIsNotTouched(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tasks.db")
	db := open(t, p, "s1", nil)
	var before int
	db.QueryRow("PRAGMA schema_version").Scan(&before)
	db.Close()
	db2 := open(t, p, "s1", nil)
	var after int
	db2.QueryRow("PRAGMA schema_version").Scan(&after)
	if before != after {
		t.Errorf("schema_version %d → %d", before, after)
	}
}

func TestSessionViewsAndGuards(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tasks.db")
	a := open(t, p, "a", nil)
	ins := func(db *DB, id, sess string) error {
		_, err := db.Exec(`INSERT INTO main.tasks (id, project, title, created_at, updated_at, herdr_session) VALUES (?, 'p', 't', 't', 't', ?)`, id, sess)
		return err
	}
	if err := ins(a, "T-a", "a"); err != nil {
		t.Fatalf("insert own session: %v", err)
	}
	if err := ins(a, "T-x", "b"); err == nil || !strings.Contains(err.Error(), "別の herdr セッション") {
		t.Fatalf("insert other session: err = %v, want guard", err)
	}
	b := open(t, p, "b", nil)
	if err := ins(b, "T-b", "b"); err != nil {
		t.Fatalf("insert b: %v", err)
	}
	count := func(db *DB, q string) int {
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(a, "SELECT COUNT(*) FROM tasks"); n != 1 {
		t.Errorf("a sees %d tasks, want 1", n)
	}
	if n := count(a, "SELECT COUNT(*) FROM main.tasks"); n != 2 {
		t.Errorf("main.tasks = %d, want 2", n)
	}
	if _, err := a.Exec(`UPDATE main.tasks SET title='x' WHERE id='T-b'`); err == nil {
		t.Error("update of other session's row was not stopped")
	}
	if _, err := a.Exec(`DELETE FROM main.tasks WHERE id='T-b'`); err == nil {
		t.Error("delete of other session's row was not stopped")
	}
	// 以下は taskboard/test/cases/89_session_guard.sh から(bash 版の sql() を直接試していたもの)
	if _, err := a.Exec(`UPDATE main.tasks SET herdr_session='b' WHERE id='T-a'`); err == nil {
		t.Error("moving a row to another session was not stopped")
	}
	if _, err := a.Exec(`UPDATE main.tasks SET title='ok' WHERE herdr_session='a'`); err != nil {
		t.Errorf("update of own rows: %v", err)
	}
	if _, err := a.Exec(`UPDATE tasks SET title='y'`); err == nil || !strings.Contains(err.Error(), "it is a view") {
		t.Errorf("write through the view: err = %v, want 'cannot modify ... view'", err)
	}
	if _, err := a.Exec(`INSERT INTO main.config (herdr_session, key, body, updated_by, updated_at) VALUES ('*', 'limits', 'x', 'h', 'x')`); err != nil {
		t.Errorf("config '*' row: %v", err)
	}
	if _, err := a.Exec(`INSERT INTO main.config (herdr_session, key, body, updated_by, updated_at) VALUES ('b', 'limits', 'x', 'h', 'x')`); err == nil || !strings.Contains(err.Error(), "(config)") {
		t.Errorf("config of another session: err = %v, want guard", err)
	}
}

func TestFailedMigrationKeepsVersion(t *testing.T) {
	fsys := fstest.MapFS{}
	ms, _ := Migrations(schemafs.FS)
	for _, m := range ms {
		fsys[m.Name] = &fstest.MapFile{Data: []byte(m.SQL)}
	}
	fsys["999_broken.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE broken (;\n")}
	p := filepath.Join(t.TempDir(), "tasks.db")
	open(t, p, "s", nil).Close()
	if _, err := Open(p, "s", &Options{Schema: fsys}); err == nil || !strings.Contains(err.Error(), "999_broken.sql") {
		t.Fatalf("err = %v, want migration failure", err)
	}
	db := open(t, p, "s", nil)
	if v, _ := db.UserVersion(); v != Latest() {
		t.Errorf("user_version = %d, want %d", v, Latest())
	}
}

func TestAlreadyMigratedIsNotRunTwice(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "tasks.db"), "s", nil)
	if _, err := db.Exec("PRAGMA user_version=999"); err != nil {
		t.Fatal(err)
	}
	dup := Migration{Version: 999, Name: "999_dup.sql",
		SQL: "INSERT INTO main.tasks (id, project, title, created_at, updated_at, herdr_session) VALUES ('T-dup','p','t','t','t','s');"}
	if err := db.applyMigration(dup); err == nil {
		t.Fatal("guard did not stop a migration that already ran")
	}
	var n int
	db.QueryRow("SELECT COUNT(*) FROM main.tasks WHERE id='T-dup'").Scan(&n)
	if n != 0 {
		t.Errorf("rows = %d, want 0", n)
	}
	if v, _ := db.UserVersion(); v != 999 {
		t.Errorf("user_version = %d, want 999", v)
	}
}

func TestNoSchemaFilesCreatesNoDB(t *testing.T) {
	p := filepath.Join(t.TempDir(), "none", "tasks.db")
	if _, err := Open(p, "s", &Options{Schema: fstest.MapFS{}}); err == nil {
		t.Fatal("want error")
	}
	if _, err := os.Stat(filepath.Dir(p)); !os.IsNotExist(err) {
		t.Errorf("directory was created: %v", err)
	}
}

func TestSessionTablesListIsNotEmpty(t *testing.T) {
	ts := SessionTables()
	if len(ts) == 0 || ts[0] == "" {
		t.Fatalf("SessionTables() = %v", ts)
	}
	for _, x := range ts {
		if strings.ContainsAny(x, " #") {
			t.Errorf("bad entry %q", x)
		}
	}
}

// 020 の互換ビュー(alerts / proposals)も、このセッションの行だけに絞る。書き込みはスキーマの INSTEAD OF トリガーがチケットへ振り分ける
func TestCompatViewsAreSessionScoped(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tasks.db")
	a := open(t, p, "a", nil)
	b := open(t, p, "b", nil)
	add := func(db *DB, sess, title string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO main.alerts (herdr_session, fingerprint, title, source, status, first_seen, last_seen) VALUES (?, 'f', ?, 'cli', 'new', 't', 't')`, sess, title); err != nil {
			t.Fatalf("insert alert: %v", err)
		}
	}
	add(a, "a", "x")
	add(b, "b", "y")
	var got string
	if err := a.QueryRow(`SELECT group_concat(id || ':' || title || ':' || task_id) FROM alerts`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "1:x:T-alert-001" {
		t.Errorf("a sees %q, want 1:x:T-alert-001", got)
	}
	if err := a.QueryRow(`SELECT status FROM tasks WHERE id='T-alert-001'`).Scan(&got); err != nil || got != "todo" {
		t.Errorf("ticket status = %q, %v", got, err)
	}
	if _, err := a.Exec(`UPDATE main.alerts SET status='closed' WHERE id=2`); err == nil {
		t.Error("update of other session's alert was not stopped")
	}
}

func TestWriteTxCommitsAndRollsBack(t *testing.T) {
	fsys := fstest.MapFS{"001_t.sql": &fstest.MapFile{Data: []byte("CREATE TABLE t (v INTEGER);\n")}}
	db := open(t, filepath.Join(t.TempDir(), "tasks.db"), "s", &Options{Schema: fsys, NoSession: true})
	ctx := context.Background()
	count := func() int {
		var n int
		// 接続は 1 本なので、WriteTx が接続を返していなければここで止まる
		if err := db.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	if err := WriteTx(ctx, db.DB, func(c *sql.Conn) error {
		_, err := c.ExecContext(ctx, `INSERT INTO t VALUES (1)`)
		return err
	}); err != nil {
		t.Fatalf("WriteTx: %v", err)
	}
	if n := count(); n != 1 {
		t.Fatalf("after commit: %d rows, want 1", n)
	}
	boom := errors.New("boom")
	err := WriteTx(ctx, db.DB, func(c *sql.Conn) error {
		if _, err := c.ExecContext(ctx, `INSERT INTO t VALUES (2)`); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	if n := count(); n != 1 {
		t.Fatalf("after rollback: %d rows, want 1", n)
	}
}

func TestWriteTxRollsBackAfterCancel(t *testing.T) {
	fsys := fstest.MapFS{"001_t.sql": &fstest.MapFile{Data: []byte("CREATE TABLE t (v INTEGER);\n")}}
	db := open(t, filepath.Join(t.TempDir(), "tasks.db"), "s", &Options{Schema: fsys, NoSession: true})
	ctx, cancel := context.WithCancel(context.Background())
	err := WriteTx(ctx, db.DB, func(c *sql.Conn) error {
		if _, err := c.ExecContext(ctx, `INSERT INTO t VALUES (1)`); err != nil {
			return err
		}
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	// 取り消しが流れていれば、同じ(唯一の)接続で次のトランザクションを始められ、行は残っていない
	if err := WriteTx(context.Background(), db.DB, func(c *sql.Conn) error {
		_, err := c.ExecContext(context.Background(), `INSERT INTO t VALUES (2)`)
		return err
	}); err != nil {
		t.Fatalf("WriteTx after cancel: %v", err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows = %d (%v), want 1", n, err)
	}
}
