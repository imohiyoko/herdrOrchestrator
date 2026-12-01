package agents

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

func TestLease(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "tasks.db"), "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if ok, _ := AcquireLease(db.DB, "s1", "w1", "a", "sleep", time.Minute); !ok {
		t.Fatal("first acquire failed")
	}
	if ok, _ := AcquireLease(db.DB, "s1", "w1", "b", "wake", time.Minute); ok {
		t.Fatal("second holder took a live lease")
	}
	if h, p := LeaseHolder(db.DB, "s1", "w1"); h != "a" || p != "sleep" {
		t.Fatalf("holder = %q %q", h, p)
	}
	if ok, _ := AcquireLease(db.DB, "s1", "w2", "b", "wake", time.Minute); !ok {
		t.Fatal("another agent's lease is independent")
	}
	ReleaseLease(db.DB, "s1", "w1", "b") // 持ち主でなければ返せない
	if h, _ := LeaseHolder(db.DB, "s1", "w1"); h != "a" {
		t.Fatalf("a non-holder released the lease (holder %q)", h)
	}
	ReleaseLease(db.DB, "s1", "w1", "a")
	if ok, _ := AcquireLease(db.DB, "s1", "w1", "b", "wake", -time.Second); !ok { // 取れるが、すぐに期限切れ
		t.Fatal("acquire after release failed")
	}
	if ok, _ := AcquireLease(db.DB, "s1", "w1", "c", "deliver", time.Minute); !ok {
		t.Fatal("an expired lease was not taken over")
	}
	for ttl, want := range map[time.Duration]time.Duration{10 * time.Second: 8 * time.Second, 2 * time.Second: time.Second, time.Second: 500 * time.Millisecond} {
		if w := LeaseWork(ttl); w != want {
			t.Fatalf("LeaseWork(%v) = %v, want %v", ttl, w, want)
		}
	}
}

// 起こし終えた借用を届け物の借用に替える。持っていない holder では替えない(false)。
func TestHandOverToDeliver(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "tasks.db"), "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if ok, err := AcquireLease(db.DB, "s1", "w1", "wake:1", "wake", time.Minute); err != nil || !ok {
		t.Fatalf("acquire: %v %v", ok, err)
	}
	if HandOverToDeliver(db.DB, "s1", "w1", "other:1", time.Minute) {
		t.Fatal("a holder that does not hold the lease handed it over")
	}
	if !HandOverToDeliver(db.DB, "s1", "w1", "wake:1", time.Minute) {
		t.Fatal("the holder could not hand the lease over")
	}
	if _, p := LeaseHolder(db.DB, "s1", "w1"); p != "deliver" {
		t.Fatalf("purpose after hand-over: %q", p)
	}
	ReleaseLease(db.DB, "s1", "w1", "wake:1") // 起こした側の返却は、替えたあとは何もしない
	if ok, _ := AcquireLease(db.DB, "s1", "w1", "sleep:1", "sleep", time.Minute); ok {
		t.Fatal("sleep took the lease right after a wake")
	}
	if ok, _ := AcquireDeliverLease(db.DB, "s1", "w1", "deliver:2", time.Minute); !ok {
		t.Fatal("a delivery could not share the handed-over lease")
	}
}
