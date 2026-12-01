package agents

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

// 同期は借用を取らないので、眠らせる前に読んだ一覧を、眠ったあとに書くことがある。その古い一覧で sleeping を戻さない。
func TestSyncKeepsSleepingAgainstStaleList(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "tasks.db"), "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	list := []byte(`{"result":{"agents":[{"pane_id":"w:p1","name":"w1","agent_session":{"value":"s-1"}}]}}`)
	at := func(d time.Duration) string { return time.Now().UTC().Add(d).Format("2006-01-02T15:04:05Z") }
	state := func() (s, pane string) {
		_ = db.QueryRow(`SELECT state, COALESCE(pane_id,'') FROM main.agents WHERE name='w1'`).Scan(&s, &pane)
		return
	}
	if err := syncRows(db.DB, "s1", list, at(0)); err != nil {
		t.Fatal(err)
	}
	// 一覧を読んだ(seen)あとに眠った
	if _, err := db.Exec(`UPDATE main.agents SET state='sleeping', pane_id=NULL, slept_at=? WHERE name='w1'`, at(0)); err != nil {
		t.Fatal(err)
	}
	if err := syncRows(db.DB, "s1", list, at(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if s, p := state(); s != "sleeping" || p != "" {
		t.Fatalf("a stale list overwrote sleeping: %s %q", s, p)
	}
	// 眠ったあとに読んだ一覧に居る(人が起動し直した): running
	if err := syncRows(db.DB, "s1", list, at(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if s, p := state(); s != "running" || p != "w:p1" {
		t.Fatalf("a fresh list did not mark it running: %s %q", s, p)
	}
}
