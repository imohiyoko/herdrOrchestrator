package agent

import (
	"path/filepath"
	"testing"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

// 同期のあと、枠を数える前に借用が切れた waking も数える(起こす側が落ちても agent は動いていることがある)。
// 同期を通さずに ReserveWake だけを呼び、その間の状態を作る。
func TestReserveWakeCountsWakingWithExpiredLease(t *testing.T) {
	t.Setenv("TB_LIMIT_MAX_RUNNING_AGENTS", "1")
	db, err := store.Open(filepath.Join(t.TempDir(), "tasks.db"), "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO main.agents(herdr_session,name,state,created_by,created_at,updated_at) VALUES('s1','w1','waking','t','x','x'),('s1','w2','sleeping','t','x','x')`,
		`INSERT INTO main.agent_leases(herdr_session,name,holder,purpose,acquired_at,expires_at) VALUES('s1','w1','gone','wake','2000-01-01T00:00:00.000Z','2000-01-01T00:05:00.000Z')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if why, ok := ReserveWake(db, "w2"); ok {
		t.Fatal("an expired-lease waking agent was not counted toward the limit")
	} else if why == "" {
		t.Fatal("refused without a reason")
	}
	var s string
	_ = db.QueryRow(`SELECT state FROM main.agents WHERE name='w2'`).Scan(&s)
	if s != "sleeping" {
		t.Fatalf("w2 should stay sleeping, got %s", s)
	}
	// 片付け(w1 を止める)のあとは確保できる
	if _, err := db.Exec(`UPDATE main.agents SET state='stopped' WHERE name='w1'`); err != nil {
		t.Fatal(err)
	}
	if why, ok := ReserveWake(db, "w2"); !ok {
		t.Fatalf("should reserve after cleanup: %s", why)
	}
}
