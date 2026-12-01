package agent

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

// ふつうの起動の登録(Register)は起動枠の確保を兼ねる(ADR 0010 の 3)。上限なら何も書かず NoSlotError、
// 自分の行は数えず、ReserveWake で確保済みの waking はそのまま通す。
func TestRegisterReservesSlot(t *testing.T) {
	t.Setenv("TB_LIMIT_MAX_RUNNING_AGENTS", "2")
	t.Setenv("TB_LIMIT_MIN_FREE_MEMORY_PCT", "0")
	db, err := store.Open(filepath.Join(t.TempDir(), "tasks.db"), "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO main.agents(herdr_session,name,state,created_by,created_at,updated_at) VALUES('s1','r1','running','t','x','x'),('s1','w1','waking','t','x','x'),('s1','st','stopped','t','x','x')`); err != nil {
		t.Fatal(err)
	}
	stateOf := func(n string) string {
		var s string
		_ = db.QueryRow(`SELECT COALESCE(state,'') FROM main.agents WHERE name=?`, n).Scan(&s)
		return s
	}
	var ns *NoSlotError
	// 新しい名前(台帳に行が無い): 動作中 2(running + waking)で上限 2 → 書かない
	if err := Register(db, "n1", "/tmp", "", "", "t", "unknown", "", KindDefault); !errors.As(err, &ns) {
		t.Fatalf("new agent over the limit: want NoSlotError, got %v", err)
	}
	if s := stateOf("n1"); s != "" {
		t.Fatalf("refused registration left a row (%s)", s)
	}
	// 止まっている行の revive も同じく拒否し、stopped のまま
	if err := Register(db, "st", "/tmp", "", "", "t", "unknown", "", KindDefault); !errors.As(err, &ns) {
		t.Fatalf("revive over the limit: want NoSlotError, got %v", err)
	}
	if s := stateOf("st"); s != "stopped" {
		t.Fatalf("refused revive changed the row to %s", s)
	}
	// 確保済みの waking(起こす途中)は数え直さずに通し、waking のまま
	if err := Register(db, "w1", "/tmp", "", "", "t", KillKeep, "", KindDefault); err != nil {
		t.Fatalf("waking row must pass: %v", err)
	}
	if s := stateOf("w1"); s != "waking" {
		t.Fatalf("waking row became %s", s)
	}
	// すでに running の行の登録し直しは自分を数えない(上限ちょうどでも通る)
	if err := Register(db, "r1", "/tmp", "", "", "t", "unknown", "", KindDefault); err != nil {
		t.Fatalf("own running row must not count against itself: %v", err)
	}
	// 1 つ空けば新しい名前を running で登録できる
	if _, err := db.Exec(`UPDATE main.agents SET state='stopped' WHERE name='r1'`); err != nil {
		t.Fatal(err)
	}
	if err := Register(db, "n1", "/tmp", "", "", "t", "unknown", "", KindDefault); err != nil {
		t.Fatalf("should register with a free slot: %v", err)
	}
	if s := stateOf("n1"); s != "running" {
		t.Fatalf("n1 should be running, got %s", s)
	}
}
