package agent

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/imohiyoko/herdrorchestrator/internal/agents"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/transport"
)

// 状態を読んでから届け物の借用を取るまでに眠らされた(眠り終えて借用が空いていた)なら、送らない。
// 取った借用は返し、眠っている宛先として扱う(ここでは起こせないので Failed。閉じた pane には送らない)。
func TestWakeForDeliverySleptBetweenReadAndLease(t *testing.T) {
	t.Setenv("HERDR_BIN", filepath.Join(t.TempDir(), "no-such-herdr"))
	db, err := store.Open(filepath.Join(t.TempDir(), "tasks.db"), "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO main.agents(herdr_session,name,state,session_id,cwd,created_by,created_at,updated_at) VALUES('s1','w1','running','sess','/','t','x','x')`); err != nil {
		t.Fatal(err)
	}
	orig := afterDeliverLease
	defer func() { afterDeliverLease = orig }()
	afterDeliverLease = func() { // 眠らせる操作が、ここで眠り終えた
		_, _ = db.Exec(`UPDATE main.agents SET state='sleeping', pane_id=NULL WHERE name='w1'`)
	}
	var out bytes.Buffer
	rc, handled := wakeForDelivery(db.DB, "s1", "w1", "hello", "O-1", "send", &out)
	if !handled || rc == transport.Sent {
		t.Fatalf("sent to an agent that was put to sleep: rc=%d handled=%v (%s)", rc, handled, out.String())
	}
	if _, p := agents.LeaseHolder(db.DB, "s1", "w1"); p == "deliver" {
		t.Fatalf("the deliver lease was kept after the target fell asleep")
	}
	// 眠っていなければ(動いたまま)、借用を持ってふつうに送る(handled=false)
	afterDeliverLease = func() {}
	_, _ = db.Exec(`UPDATE main.agents SET state='running' WHERE name='w1'; DELETE FROM main.agent_leases`)
	if _, handled := wakeForDelivery(db.DB, "s1", "w1", "hello", "O-2", "send", &out); handled {
		t.Fatalf("a running target should be sent as before: %s", out.String())
	}
}
