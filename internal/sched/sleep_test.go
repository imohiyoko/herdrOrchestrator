package sched

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

// 眠っている宛先は herdr の一覧にいないが、プロンプト型のジョブは失敗にせず、送るとき(tb system-send)に起こす(ADR 0010 の段 B)。
func TestAgentStateSleepingTarget(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "tasks.db")
	db, err := store.Open(dbPath, "s1", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO main.agents(herdr_session,name,state,created_by,created_at,updated_at) VALUES('s1','zz','sleeping','t','x','x'),('s1','ww','waking','t','x','x'),('s1','ss','stopped','t','x','x')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	herdr := filepath.Join(dir, "herdr")
	if err := os.WriteFile(herdr, []byte("#!/bin/sh\necho '{\"result\":{\"agents\":[]}}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ target, state string }{{"zz", "sleeping"}, {"ww", "waking"}, {"ss", ""}} {
		var out bytes.Buffer
		tk := &ticker{TickEnv: TickEnv{Env: Env{DB: dbPath, Session: "s1"}, Herdr: herdr, Dry: true}, j: &Job{Name: "j", Target: c.target}, loc: time.UTC, stdout: &out, stderr: &out}
		ok := tk.agentState()
		if c.state == "" {
			if ok || !strings.Contains(out.String(), "一意に解決できない") {
				t.Errorf("%s: a stopped target should still fail: ok=%v %s", c.target, ok, out.String())
			}
			continue
		}
		if !ok || tk.state != c.state {
			t.Errorf("%s: got ok=%v state=%q, want %q (%s)", c.target, ok, tk.state, c.state, out.String())
		}
	}
}
