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

// 034: 連番だったスプリントの ID が <project>-<ISO 週> になり、タスクと履歴の参照も写る。
func TestSprintTextIDMigration(t *testing.T) {
	old := fstest.MapFS{}
	ents, err := schemafs.FS.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "034_") || strings.HasPrefix(e.Name(), "035_") {
			continue
		}
		b, _ := schemafs.FS.ReadFile(e.Name())
		old[e.Name()] = &fstest.MapFile{Data: b}
	}
	p := filepath.Join(t.TempDir(), "tasks.db")
	db := open(t, p, "s1", &Options{Schema: old, NoSession: true})
	for _, q := range []string{
		// 12/07(月)の週 = 2026W50、12/13(日)も同じ週、2027-01-01(金)は ISO では 2026W53。開始日なしは s<旧番号>。同じ週が重なったら旧番号を足す
		`INSERT INTO sprints (id, project, name, start_date, state, created_at, herdr_session) VALUES
		 (1,'ledger','a','2026-12-07','active','t','s1'), (2,'ledger','b','2026-12-13','closed','t','s1'),
		 (3,'ledger','c','2027-01-01','planned','t','s1'), (4,'ledger','d',NULL,'planned','t','s1'), (5,'other','e','2026-12-07','planned','t','s2')`,
		`INSERT INTO tasks (id, project, title, created_at, updated_at, herdr_session, sprint_id) VALUES
		 ('T-ledger-001','ledger','x','t','t','s1',1), ('T-ledger-002','ledger','y','t','t','s1',3), ('T-ledger-003','ledger','z','t','t','s1',NULL)`,
		`INSERT INTO task_events (herdr_session, task_id, kind, old, new, actor, created_at) VALUES
		 ('s1','T-ledger-001','sprint',NULL,'S-1','human','t'), ('s1','T-ledger-001','sprint','S-1','S-3','human','t'), ('s1','T-ledger-001','status','S-1','x','human','t')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()
	db = open(t, p, "s1", &Options{NoSession: true})
	ids := map[string]string{}
	rows, err := db.Query(`SELECT id, state FROM sprints WHERE herdr_session='s1' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, st string
		rows.Scan(&id, &st)
		ids[id] = st
	}
	rows.Close()
	want := map[string]string{"ledger-2026W50": "active", "ledger-2026W50-2": "closed", "ledger-2026W53": "planned", "ledger-s4": "planned"}
	if len(ids) != len(want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	for k, v := range want {
		if ids[k] != v {
			t.Errorf("ids = %v, want %v", ids, want)
			break
		}
	}
	var other string
	if err := db.QueryRow(`SELECT id FROM sprints WHERE herdr_session='s2'`).Scan(&other); err != nil || other != "other-2026W50" {
		t.Errorf("別 session のスプリント = %q, %v", other, err)
	}
	var s1, s2 string
	var s3 sql.NullString
	db.QueryRow(`SELECT sprint_id FROM tasks WHERE id='T-ledger-001'`).Scan(&s1)
	db.QueryRow(`SELECT sprint_id FROM tasks WHERE id='T-ledger-002'`).Scan(&s2)
	db.QueryRow(`SELECT sprint_id FROM tasks WHERE id='T-ledger-003'`).Scan(&s3)
	if s1 != "ledger-2026W50" || s2 != "ledger-2026W53" || s3.Valid {
		t.Errorf("tasks.sprint_id = %q %q %v", s1, s2, s3)
	}
	var ev string
	db.QueryRow(`SELECT group_concat(COALESCE(old,'-')||'>'||new, ' ') FROM task_events WHERE kind='sprint' ORDER BY id`).Scan(&ev)
	if ev != "->S-ledger-2026W50 S-ledger-2026W50>S-ledger-2026W53" {
		t.Errorf("履歴 = %q", ev)
	}
	var other2 string
	db.QueryRow(`SELECT old FROM task_events WHERE kind='status'`).Scan(&other2)
	if other2 != "S-1" {
		t.Errorf("sprint 以外の履歴は触らない: %q", other2)
	}
	// active は project ごとに 1 つ(索引が張り直されている)
	if _, err := db.Exec(`INSERT INTO sprints (id, project, name, state, created_at, herdr_session) VALUES ('ledger-x','ledger','n','active','t','s1')`); err == nil {
		t.Errorf("sprints_one_active が効いていない")
	}
}
