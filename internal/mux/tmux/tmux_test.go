package tmux

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// 画面の文字から状態を推し量る(既定は Claude Code の表示)。
func TestStatus(t *testing.T) {
	clearStatusEnv(t)
	for _, c := range []struct {
		screen, want string
		ready        bool
	}{
		{"✻ Thinking… (esc to interrupt)", "working", false},
		{"Do you want to proceed?\n❯ 1. Yes\n  2. No", "blocked", false},
		{"╭───╮\n│ > │\n╰───╯\n  ? for shortcuts", "idle", true},
		{"", "idle", false},
		{"Do you want to refactor this too?", "idle", false}, // 会話の中の問いかけは blocked にしない
	} {
		if st, r := Status(c.screen); st != c.want || r != c.ready {
			t.Errorf("Status(%q) = %s %v, want %s %v", c.screen, st, r, c.want, c.ready)
		}
	}
	t.Setenv("HERDR_TMUX_WORKING_RE", `BUSY`)
	if st, _ := Status("BUSY now"); st != "working" {
		t.Errorf("HERDR_TMUX_WORKING_RE が効かない: %s", st)
	}
}

func TestSessionOf(t *testing.T) {
	if s, a := sessionOf("claude", []string{"--resume", "abc"}); s != "abc" || len(a) != 2 {
		t.Errorf("--resume: %q %v", s, a)
	}
	if s, a := sessionOf("claude", []string{"--model", "x"}); len(s) != 36 || a[0] != "--session-id" || a[1] != s {
		t.Errorf("新しい会話: %q %v", s, a)
	}
	if s, a := sessionOf("codex", nil); s != "" || len(a) != 0 {
		t.Errorf("claude 以外: %q %v", s, a)
	}
}

// lock は持ち主が動いている間は消されず、持ち主がいなくなったものだけ取り直せる。
func TestLockPane(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("HERDR_TMUX_SOCKET", "/x/sock")
	m := &Mux{Session: "s"}
	unlock, err := m.lockPane("%1")
	if err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(filepath.Join(os.TempDir(), "herdr-tmux-*.lock"))
	if len(matches) != 1 || lockStale(matches[0]) {
		t.Fatalf("自分の lock: %v", matches)
	}
	unlock()
	// 持ち主のいない lock(存在しない pid)は取り直せる
	os.WriteFile(matches[0], []byte("999999999"), 0o600)
	if !lockStale(matches[0]) {
		t.Errorf("持ち主のいない lock を古いとみなさない")
	}
	if unlock, err := m.lockPane("%1"); err != nil {
		t.Errorf("取り直し: %v", err)
	} else {
		unlock()
	}
}

// clearStatusEnv は状態を推し量る正規表現の上書きを外す(使う人の環境の設定を受け継がない)。
func clearStatusEnv(t *testing.T) {
	for _, k := range []string{"HERDR_TMUX_WORKING_RE", "HERDR_TMUX_BLOCKED_RE", "HERDR_TMUX_READY_RE"} {
		t.Setenv(k, "")
	}
}

// 本物の tmux(テスト専用の socket)の上で、部品が使う herdr のコマンドが herdr と同じ形で答えるか。
func TestWithTmux(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("tmux が無い")
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux が無い")
	}
	clearStatusEnv(t)
	dir := t.TempDir()
	sock := filepath.Join(dir, "sock")
	t.Setenv("HERDR_TMUX_SOCKET", sock)
	t.Setenv("HERDR_TMUX_PASTE_DELAY_MS", "50")
	t.Cleanup(func() { exec.Command("tmux", "-S", sock, "kill-server").Run() })
	// 疑似 agent: 起動の引数と HERDR_PANE_ID を出し、受け取った行を返す。work で始まる行の間は「作業中」の表示
	fake := filepath.Join(dir, "fake-claude")
	if err := os.WriteFile(fake, []byte(`#!/bin/sh
echo "args: $*"
echo "pane=$HERDR_PANE_ID mux=$HERDR_MUX"
echo "? for shortcuts"
while IFS= read -r line; do
  echo "got: $line"
  case $line in
    work*) echo "(esc to interrupt)"; sleep 1; clear ;;
    quit) exit 0 ;;
  esac
  echo "? for shortcuts"
done
`), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HERDR_TMUX_CMD_CLAUDE", shellQuote(fake)) // sh -c の文字列になる(一時ディレクトリに空白があっても動くように)

	call := func(args ...string) (map[string]any, string, int) {
		t.Helper()
		var out, errb bytes.Buffer
		rc := Run(args, &out, &errb)
		var v map[string]any
		json.Unmarshal(out.Bytes(), &v)
		return v, out.String(), rc
	}
	get := func(v map[string]any, path ...string) any {
		var x any = v
		for _, p := range path {
			m, _ := x.(map[string]any)
			x = m[p]
		}
		return x
	}
	waitFor := func(what string, f func() bool) {
		t.Helper()
		for i := 0; i < 50; i++ {
			if f() {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("待っても %s にならない", what)
	}

	if v, _, rc := call("workspace", "list"); rc != 0 || len(get(v, "result", "workspaces").([]any)) != 0 {
		t.Fatalf("サーバが無いときの workspace list は空: %v %d", v, rc)
	}
	v, raw, rc := call("workspace", "create", "--cwd", dir, "--label", "team:a", "--no-focus")
	root, _ := get(v, "result", "root_pane", "pane_id").(string)
	ws, _ := get(v, "result", "workspace", "workspace_id").(string)
	if rc != 0 || root == "" || ws == "" {
		t.Fatalf("workspace create: %s", raw)
	}
	if v, _, _ := call("workspace", "list"); get(v, "result", "workspaces").([]any)[0].(map[string]any)["label"] != "team:a" {
		t.Errorf("ラベル: %v", v)
	}
	v, raw, _ = call("pane", "split", root, "--direction", "down", "--no-focus")
	p2, _ := get(v, "result", "pane", "pane_id").(string)
	if p2 == "" || p2 == root {
		t.Fatalf("pane split: %s", raw)
	}
	if v, _, _ := call("pane", "list", "--workspace", ws); len(get(v, "result", "panes").([]any)) != 2 {
		t.Errorf("pane list: %v", v)
	}
	if v, raw, _ := call("pane", "process-info", "--pane", root); get(v, "result", "process_info", "shell_pid") == nil {
		t.Errorf("process-info: %s", raw)
	}

	if _, raw, rc := call("agent", "start", "w1", "--kind", "claude", "--pane", root, "--", "--model", "sonnet"); rc != 0 {
		t.Fatalf("agent start: %s", raw)
	}
	if _, _, rc := call("agent", "start", "w1", "--kind", "claude", "--pane", p2); rc == 0 {
		t.Errorf("同じ名前の 2 つ目の agent start が通った")
	}
	waitFor("起動", func() bool {
		v, _, rc := call("agent", "get", "w1")
		return rc == 0 && get(v, "result", "agent", "interactive_ready") == true
	})
	_, scr, _ := call("agent", "read", "w1", "--source", "recent", "--lines", "10", "--format", "text")
	if !strings.Contains(scr, "pane="+root+" mux=tmux") || !strings.Contains(scr, "--session-id") || !strings.Contains(scr, "--model sonnet") {
		t.Errorf("agent の環境と引数: %s", scr)
	}
	v, _, _ = call("agent", "list")
	as := get(v, "result", "agents").([]any)
	if len(as) != 1 || as[0].(map[string]any)["name"] != "w1" || as[0].(map[string]any)["pane_id"] != root {
		t.Fatalf("agent list: %v", v)
	}
	if s, _ := get(as[0].(map[string]any), "agent_session", "value").(string); len(s) != 36 {
		t.Errorf("agent_session: %v", as[0])
	}

	if _, raw, rc := call("agent", "prompt", "w1", "work 1\nline 2"); rc != 0 {
		t.Fatalf("agent prompt: %s", raw)
	}
	waitFor("working", func() bool { v, _, _ := call("agent", "get", "w1"); return get(v, "result", "agent", "agent_status") == "working" })
	waitFor("idle", func() bool { v, _, _ := call("agent", "get", "w1"); return get(v, "result", "agent", "agent_status") == "idle" })

	// 同じ pane への送信が重なっても、どちらの本文も 1 回ずつ届く
	done := make(chan int, 2)
	for _, msg := range []string{"para-A", "para-B"} {
		go func(msg string) {
			var out, errb bytes.Buffer
			done <- Run([]string{"agent", "prompt", "w1", msg}, &out, &errb)
		}(msg)
	}
	if a, b := <-done, <-done; a != 0 || b != 0 {
		t.Fatalf("並行の prompt: %d %d", a, b)
	}
	waitFor("並行の本文", func() bool {
		_, scr, _ := call("agent", "read", "w1", "--lines", "30")
		return strings.Count(scr, "got: para-A") == 1 && strings.Count(scr, "got: para-B") == 1
	})

	// 改名先が別の動いている agent の名前なら断る
	if _, raw, rc := call("agent", "start", "w2", "--kind", "claude", "--pane", p2); rc != 0 {
		t.Fatalf("agent start w2: %s", raw)
	}
	if v, _, rc := call("agent", "rename", "w1", "w2"); rc != 1 || get(v, "error", "code") != "agent_name_taken" {
		t.Errorf("使われている名前への rename: %d %v", rc, v)
	}
	if _, _, rc := call("agent", "rename", "w1", root); rc == 0 {
		t.Errorf("pane の ID の形の名前への rename が通った")
	}
	if _, raw, rc := call("agent", "rename", "w1", "w9"); rc != 0 {
		t.Fatalf("rename: %s", raw)
	}
	if _, _, rc := call("agent", "get", "w9"); rc != 0 {
		t.Errorf("rename の後の get")
	}
	// agent が終わると一覧から消え、pane はシェルに戻って残る
	call("agent", "prompt", "w2", "quit")
	call("agent", "prompt", "w9", "quit")
	waitFor("終了", func() bool { v, _, _ := call("agent", "list"); return len(get(v, "result", "agents").([]any)) == 0 })
	if v, raw, rc := call("agent", "get", "w9"); rc != 1 || get(v, "error", "code") != "agent_not_found" {
		t.Errorf("終わった agent の get: %d %s", rc, raw)
	}
	if v, _, _ := call("pane", "list", "--workspace", ws); len(get(v, "result", "panes").([]any)) != 2 {
		t.Errorf("agent が終わっても pane は残る: %v", v)
	}

	// 同じ pane で起動し直すと、前の起動の「終わった」の印に引きずられず一覧に載る
	if _, raw, rc := call("agent", "start", "w1", "--kind", "claude", "--pane", root); rc != 0 {
		t.Fatalf("起動し直し: %s", raw)
	}
	waitFor("起動し直し", func() bool { _, _, rc := call("agent", "get", "w1"); return rc == 0 })

	if _, _, rc := call("pane", "close", p2); rc != 0 {
		t.Errorf("pane close")
	}
	if _, _, rc := call("workspace", "close", ws); rc != 0 {
		t.Errorf("workspace close")
	}
	if _, _, rc := call("nope"); rc != 2 {
		t.Errorf("知らないコマンドは 2")
	}
}
