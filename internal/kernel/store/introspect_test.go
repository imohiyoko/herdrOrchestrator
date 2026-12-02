package store

import (
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"
)

func TestIntrospection(t *testing.T) {
	fsys := fstest.MapFS{"001_t.sql": &fstest.MapFile{Data: []byte(
		"CREATE TABLE a (id INTEGER, herdr_session TEXT, note TEXT);\n" +
			"CREATE TABLE b (id INTEGER);\n" +
			"CREATE VIEW v AS SELECT id, herdr_session FROM a;\n")}}
	db := open(t, filepath.Join(t.TempDir(), "tasks.db"), "s", &Options{Schema: fsys, NoSession: true})

	if ok, err := TableExists(db, "a"); err != nil || !ok {
		t.Errorf("TableExists(a) = %v, %v; want true", ok, err)
	}
	if ok, err := TableExists(db, "nope"); err != nil || ok {
		t.Errorf("TableExists(nope) = %v, %v; want false", ok, err)
	}
	if ok, err := RelationExists(db, "v"); err != nil || !ok {
		t.Errorf("RelationExists(v) = %v, %v; want true", ok, err)
	}
	if HasTable(db, "v") {
		t.Errorf("HasTable(v) = true; a view is not a table")
	}
	if !HasColumn(db, "a", "note") || HasColumn(db, "a", "nope") || HasColumn(db, "nope", "id") {
		t.Errorf("HasColumn gave a wrong answer")
	}
	if !HasColumn(db, "v", "herdr_session") {
		t.Errorf("HasColumn(v, herdr_session) = false; views count too")
	}
	if cols, err := Columns(db, "a"); err != nil || !slices.Equal(cols, []string{"id", "herdr_session", "note"}) {
		t.Errorf("Columns(a) = %v, %v", cols, err)
	}
	if cols, err := Columns(db, "nope"); err != nil || len(cols) != 0 {
		t.Errorf("Columns(nope) = %v, %v; want empty", cols, err)
	}
	if got, err := WithColumn(db.DB, "table", "herdr_session"); err != nil || !slices.Equal(got, []string{"a"}) {
		t.Errorf("WithColumn(table) = %v, %v", got, err)
	}
	if got, err := WithColumn(db.DB, "view", "herdr_session"); err != nil || !slices.Equal(got, []string{"v"}) {
		t.Errorf("WithColumn(view) = %v, %v", got, err)
	}
}
