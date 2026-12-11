// Package tmux は herdr の代わりに tmux を使うための互換層(herdrctl mux tmux)。
//
// herdrOrchestrator の部品は herdr を CLI として呼ぶ(Go は internal/kernel/herdr、bash も同じ環境変数で実体を決める)。
// この層は、部品が使う herdr のコマンドだけを同じ引数・同じ JSON の形で受け、tmux の操作に置き換える。
// herdr の実体を lib/mux/herdr-tmux(herdrctl mux tmux を呼ぶだけ)にすれば、部品を変えずに tmux の上で動く。
//
// 対応:
//   - herdr のセッション → tmux のサーバ(socket は -L herdr-<セッション名>。HERDR_TMUX_SOCKET で -S に変える)
//   - workspace → tmux の session(表示名は @herdr_label)、tab → window、pane → pane(ID は tmux の %N)
//   - agent → @herdr_agent(名前)・@herdr_kind(claude など)・@herdr_session(会話の ID)を付けた pane
//
// herdr は agent の状態(idle / working / blocked)を自分で見分けるが、tmux は知らない。ここでは画面の文字から推し量る
// (既定は Claude Code の表示。HERDR_TMUX_WORKING_RE / HERDR_TMUX_BLOCKED_RE / HERDR_TMUX_READY_RE で変えられる)。
package tmux

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/env"
	kherdr "github.com/imohiyoko/herdrorchestrator/internal/kernel/herdr"
)

// 画面から状態を推し量る既定の正規表現(Claude Code の表示)。
const (
	defWorkingRE = `(?i)(esc to interrupt|ctrl\+c to interrupt)`
	// 確認のメニュー(❯ 1. Yes)か、許可を求める決まった文だけ。agent が会話で書いた「〜しますか」で blocked にしない
	defBlockedRE = `(?i)(❯\s*1\.\s*yes\b|do you want to (proceed|make this edit|create|allow)\b)`
	defReadyRE   = `(?m)(\? for shortcuts|^\s*[│|]?\s*>\s|^\s*❯\s*$)`
)

// sep は tmux の -F の項目の区切り(tmux は制御文字を _ に置き換えるので、タブは使えない。パスなどに出てこない並び)。
const sep = "|hs|"

// 状態を推し量るときに見る画面の末尾の行数。
const statusLines = 40

const usage = `usage: herdrctl mux tmux [--session <名前>] <herdr のコマンド>

herdr の CLI の一部を tmux の上で真似る(herdr の実体を lib/mux/herdr-tmux にして使う。docs/mux-tmux.md)。
  workspace list | create --cwd D --label L [--no-focus] | close <ID>
  pane list --workspace W | split <PANE> --direction right|down|left|up [--cwd D] [--no-focus]
       close <PANE> | process-info --pane <PANE>
  agent list | get <名前|PANE> | start <名前> --kind K --pane P [-- 引数...] | rename <名前|PANE> <新しい名前>
        read <名前|PANE> [--source recent] [--lines N] [--format text] | prompt <名前|PANE> <本文>
        send-keys <名前|PANE> <キー>...
  server   何もしない(tmux のサーバは workspace create で始まる)
  attach   この herdr セッションの tmux に入る
`

// Run は herdrctl mux tmux の入口。終了コードは 0 成功 / 1 失敗 / 2 使い方の誤り。
func Run(args []string, stdout, stderr io.Writer) int {
	session := ""
	for len(args) >= 2 && args[0] == "--session" {
		session, args = args[1], args[2:]
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stderr, usage)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	if session == "" {
		session = env.SessionName()
	}
	m := &Mux{Session: session, Out: stdout, Err: stderr}
	return m.dispatch(args)
}

// Mux は 1 回の呼び出し(1 つの herdr セッション = 1 つの tmux サーバ)。
type Mux struct {
	Session string
	Out     io.Writer
	Err     io.Writer
}

// socketArgs は tmux に付ける socket の指定。
func (m *Mux) socketArgs() []string {
	if s := os.Getenv("HERDR_TMUX_SOCKET"); s != "" {
		return []string{"-S", s}
	}
	return []string{"-L", "herdr-" + m.Session}
}

func tmuxBin() string {
	if b := os.Getenv("HERDR_TMUX_BIN"); b != "" {
		return b
	}
	return "tmux"
}

// tmux は tmux を実行して標準出力を返す。失敗したら標準エラーの 1 行目を err に入れる。
func (m *Mux) tmux(stdin []byte, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, tmuxBin(), append(m.socketArgs(), args...)...)
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	if stdin != nil {
		c.Stdin = bytes.NewReader(stdin)
	}
	if err := c.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), fmt.Errorf("%s", strings.SplitN(msg, "\n", 2)[0])
	}
	return out.String(), nil
}

// noServer は「tmux のサーバがまだ無い」失敗か(一覧は空として扱う)。
func noServer(err error) bool {
	s := strings.ToLower(err.Error())
	// socket が無い(error connecting to ... (No such file or directory))か、サーバがいない(no server running)だけ。
	// 権限不足などの接続の失敗は空の一覧にしない(agent が止まったと取り違えて、DB の行を stopped にしてしまう)
	return strings.Contains(s, "no server running") || (strings.Contains(s, "error connecting to") && strings.Contains(s, "no such file or directory"))
}

func (m *Mux) ok(v any) int {
	enc := json.NewEncoder(m.Out)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
	return 0
}

// fail は herdr と同じ形の失敗({"error":{"code","message"}} を標準出力、文言を標準エラー)。
func (m *Mux) fail(code, msg string) int {
	m.ok(map[string]any{"error": map[string]any{"code": code, "message": msg}})
	fmt.Fprintf(m.Err, "herdr-tmux: %s\n", msg)
	return 1
}

func (m *Mux) usage(msg string) int {
	m.ok(map[string]any{"error": map[string]any{"code": "usage", "message": msg}})
	fmt.Fprintf(m.Err, "herdr-tmux: %s\n%s", msg, usage)
	return 2
}

func (m *Mux) dispatch(args []string) int {
	verb := args[0]
	sub := ""
	if len(args) > 1 {
		sub = args[1]
	}
	switch verb {
	case "server":
		return 0
	case "attach":
		c := exec.Command(tmuxBin(), append(m.socketArgs(), "attach")...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			return 1
		}
		return 0
	case "workspace":
		switch sub {
		case "list":
			return m.workspaceList()
		case "create":
			return m.workspaceCreate(args[2:])
		case "close", "kill":
			if len(args) != 3 {
				return m.usage("workspace close <ID>")
			}
			return m.simple("workspace_not_found", "kill-session", "-t", args[2])
		}
	case "pane":
		switch sub {
		case "list":
			return m.paneList(args[2:])
		case "split":
			return m.paneSplit(args[2:])
		case "close":
			if len(args) != 3 {
				return m.usage("pane close <PANE>")
			}
			return m.simple("pane_not_found", "kill-pane", "-t", args[2])
		case "process-info":
			if len(args) != 4 || args[2] != "--pane" {
				return m.usage("pane process-info --pane <PANE>")
			}
			return m.processInfo(args[3])
		}
	case "agent":
		switch sub {
		case "list":
			return m.agentList()
		case "get":
			if len(args) != 3 {
				return m.usage("agent get <名前|PANE>")
			}
			return m.agentGet(args[2])
		case "start":
			return m.agentStart(args[2:])
		case "rename":
			if len(args) != 4 {
				return m.usage("agent rename <名前|PANE> <新しい名前>")
			}
			return m.agentRename(args[2], args[3])
		case "read":
			return m.agentRead(args[2:])
		case "prompt":
			if len(args) != 4 {
				return m.usage("agent prompt <名前|PANE> <本文>")
			}
			return m.agentPrompt(args[2], args[3])
		case "send-keys":
			if len(args) < 4 {
				return m.usage("agent send-keys <名前|PANE> <キー>...")
			}
			return m.agentSendKeys(args[2], args[3:])
		}
	}
	return m.usage("対応していないコマンド: " + strings.Join(args, " "))
}

func (m *Mux) simple(notFound string, args ...string) int {
	if _, err := m.tmux(nil, args...); err != nil {
		return m.fail(notFound, err.Error())
	}
	return m.ok(map[string]any{"result": map[string]any{"type": "ok"}})
}

// flags は --name value の形の引数を読む(bool は値を取らない)。残りは位置引数。
func flags(args []string, bools ...string) (map[string]string, []string, error) {
	isBool := map[string]bool{}
	for _, b := range bools {
		isBool[b] = true
	}
	f := map[string]string{}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i:]...)
			break
		}
		if strings.HasPrefix(a, "--") {
			name := strings.TrimPrefix(a, "--")
			if k, v, ok := strings.Cut(name, "="); ok {
				f[k] = v
				continue
			}
			if isBool[name] {
				f[name] = "true"
				continue
			}
			if i+1 >= len(args) {
				return nil, nil, fmt.Errorf("--%s に値がありません", name)
			}
			f[name] = args[i+1]
			i++
			continue
		}
		pos = append(pos, a)
	}
	return f, pos, nil
}

// ---- workspace ----

func (m *Mux) workspaceList() int {
	out, err := m.tmux(nil, "list-sessions", "-F", "#{session_id}|hs|#{session_name}|hs|#{@herdr_label}")
	ws := []map[string]any{}
	if err != nil && !noServer(err) {
		return m.fail("server_error", err.Error())
	}
	for _, l := range lines(out) {
		f := strings.SplitN(l, sep, 3)
		if len(f) < 3 {
			continue
		}
		label := f[2]
		if label == "" {
			label = f[1]
		}
		ws = append(ws, map[string]any{"workspace_id": f[0], "label": label, "name": f[1]})
	}
	return m.ok(map[string]any{"result": map[string]any{"workspaces": ws}, "type": "workspace_list"})
}

var reSessName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

func (m *Mux) workspaceCreate(args []string) int {
	f, _, err := flags(args, "no-focus", "focus")
	if err != nil {
		return m.usage(err.Error())
	}
	cwd := f["cwd"]
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	label := f["label"]
	base := []string{"new-session", "-d", "-P", "-F", "#{session_id}|hs|#{pane_id}", "-x", "220", "-y", "50", "-c", cwd}
	// 人が tmux attach したときに見分けやすいよう、名前はラベルから作る(重なれば tmux の自動の名前)
	var out string
	if name := strings.Trim(reSessName.ReplaceAllString(label, "-"), "-"); name != "" {
		out, err = m.tmux(nil, append(base, "-s", name)...)
	}
	if out == "" {
		out, err = m.tmux(nil, base...)
	}
	if err != nil {
		return m.fail("workspace_create_failed", err.Error())
	}
	f2 := strings.SplitN(strings.TrimSpace(out), sep, 2)
	if len(f2) != 2 {
		return m.fail("workspace_create_failed", "tmux new-session の出力を読めません: "+out)
	}
	if label != "" {
		if _, err := m.tmux(nil, "set-option", "-t", f2[0], "@herdr_label", label); err != nil {
			return m.fail("workspace_create_failed", err.Error())
		}
	}
	return m.ok(map[string]any{"result": map[string]any{
		"workspace": map[string]any{"workspace_id": f2[0], "label": label},
		"root_pane": map[string]any{"pane_id": f2[1], "workspace_id": f2[0]},
	}})
}

// ---- pane ----

// paneFmt は pane の一覧の項目(タブ区切り)。
const paneFmt = "#{pane_id}|hs|#{session_id}|hs|#{window_id}|hs|#{pane_current_path}|hs|#{pane_pid}|hs|#{pane_current_command}|hs|#{@herdr_agent}|hs|#{@herdr_kind}|hs|#{@herdr_session}|hs|#{pane_dead}|hs|#{@herdr_exited}|hs|#{@herdr_run}"

type pane struct {
	ID, WS, Tab, Cwd    string
	PID                 int
	Cmd                 string
	Agent, Kind, AgSess string
	Dead                bool
	Exited, Run         string // 終わった起動の印と、今の起動の印
}

func parsePanes(out string) []pane {
	var ps []pane
	for _, l := range lines(out) {
		f := strings.Split(l, sep)
		if len(f) < 12 {
			continue
		}
		pid, _ := strconv.Atoi(f[4])
		ps = append(ps, pane{ID: f[0], WS: f[1], Tab: f[2], Cwd: f[3], PID: pid, Cmd: f[5], Agent: f[6], Kind: f[7], AgSess: f[8], Dead: f[9] == "1", Exited: f[10], Run: f[11]})
	}
	return ps
}

func (m *Mux) allPanes() ([]pane, error) {
	out, err := m.tmux(nil, "list-panes", "-a", "-F", paneFmt)
	if err != nil {
		if noServer(err) {
			return nil, nil
		}
		return nil, err
	}
	return parsePanes(out), nil
}

func (m *Mux) paneList(args []string) int {
	f, _, err := flags(args)
	if err != nil {
		return m.usage(err.Error())
	}
	var out string
	if w := f["workspace"]; w != "" {
		out, err = m.tmux(nil, "list-panes", "-s", "-t", w, "-F", paneFmt)
	} else {
		out, err = m.tmux(nil, "list-panes", "-a", "-F", paneFmt)
		if err != nil && noServer(err) {
			out, err = "", nil
		}
	}
	if err != nil {
		return m.fail("workspace_not_found", err.Error())
	}
	ps := []map[string]any{}
	for _, p := range parsePanes(out) {
		ps = append(ps, map[string]any{"pane_id": p.ID, "workspace_id": p.WS, "tab_id": p.Tab, "cwd": p.Cwd})
	}
	return m.ok(map[string]any{"result": map[string]any{"panes": ps}, "type": "pane_list"})
}

func (m *Mux) paneSplit(args []string) int {
	f, pos, err := flags(args, "no-focus", "focus")
	if err != nil {
		return m.usage(err.Error())
	}
	if len(pos) != 1 {
		return m.usage("pane split <PANE> --direction right|down|left|up")
	}
	a := []string{"split-window", "-P", "-F", "#{pane_id}", "-t", pos[0]}
	if f["focus"] != "true" {
		a = append(a, "-d")
	}
	switch f["direction"] {
	case "", "right":
		a = append(a, "-h")
	case "left":
		a = append(a, "-h", "-b")
	case "down":
		a = append(a, "-v")
	case "up":
		a = append(a, "-v", "-b")
	default:
		return m.usage("--direction は right / down / left / up: " + f["direction"])
	}
	if f["cwd"] != "" {
		a = append(a, "-c", f["cwd"])
	} else {
		a = append(a, "-c", "#{pane_current_path}") // 分ける元の pane と同じ場所
	}
	out, err := m.tmux(nil, a...)
	if err != nil {
		return m.fail("pane_not_found", err.Error())
	}
	return m.ok(map[string]any{"result": map[string]any{"pane": map[string]any{"pane_id": strings.TrimSpace(out)}}})
}

// processInfo は pane の最初のプロセス(shell_pid)。前面のプロセスは tmux から pid が取れないので空にし、
// 動いているものはシェルの子孫として見つけてもらう(tb herdr close は ps で子孫も見る)。
func (m *Mux) processInfo(id string) int {
	out, err := m.tmux(nil, "display-message", "-p", "-t", id, "#{pane_id}|hs|#{pane_pid}")
	if err != nil {
		return m.fail("pane_not_found", err.Error())
	}
	f := strings.SplitN(strings.TrimSpace(out), sep, 2)
	if len(f) != 2 || f[0] != id {
		return m.fail("pane_not_found", "pane が見つかりません: "+id)
	}
	pid, err := strconv.Atoi(f[1])
	if err != nil {
		return m.fail("pane_not_found", "pane のプロセスが読めません: "+id)
	}
	return m.ok(map[string]any{"result": map[string]any{"process_info": map[string]any{
		"pane_id": id, "shell_pid": pid, "foreground_processes": []any{},
	}}})
}

// ---- agent ----

// alive は pane で agent が動いているか(終わってシェルに戻った・pane が死んでいるなら false)。
// 終わったことは、起動の sh -c が agent の後で @herdr_exited にその起動の印(@herdr_run)を入れて知らせる
// (前面のコマンド名は sh のままで見分けられない)。同じ pane で起動し直したとき、前の起動の知らせで新しい agent を終わったことにしない。
func (p pane) alive() bool {
	return p.Kind != "" && !p.Dead && (p.Exited == "" || p.Exited != p.Run)
}

// find は名前か pane の ID で agent の pane を探す。
func (m *Mux) find(target string) (pane, bool, error) {
	ps, err := m.allPanes()
	if err != nil {
		return pane{}, false, err
	}
	for _, p := range ps {
		if p.ID == target && p.Kind != "" {
			return p, true, nil
		}
	}
	for _, p := range ps {
		if p.Agent == target && p.alive() {
			return p, true, nil
		}
	}
	return pane{}, false, nil
}

func (m *Mux) capture(id string, n int) (string, error) {
	out, err := m.tmux(nil, "capture-pane", "-p", "-J", "-t", id, "-S", "-"+strconv.Itoa(n))
	if err != nil {
		return "", err
	}
	ls := strings.Split(strings.TrimRight(out, "\n \t"), "\n")
	if len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	return strings.Join(ls, "\n"), nil
}

// visible は今見えている画面の末尾 n 行(状態を推し量る用。履歴に流れた古い表示で working などと取り違えない)。
func (m *Mux) visible(id string, n int) (string, error) {
	out, err := m.tmux(nil, "capture-pane", "-p", "-J", "-t", id)
	if err != nil {
		return "", err
	}
	ls := strings.Split(strings.TrimRight(out, "\n \t"), "\n")
	if len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	return strings.Join(ls, "\n"), nil
}

func reFromEnv(name, def string) *regexp.Regexp {
	if s := os.Getenv(name); s != "" {
		if r, err := regexp.Compile(s); err == nil {
			return r
		}
	}
	return regexp.MustCompile(def)
}

// Status は画面の文字から agent の状態(working / blocked / idle)と、入力を受け付けられそうか(interactive_ready)を推し量る。
func Status(screen string) (status string, ready bool) {
	switch {
	case reFromEnv("HERDR_TMUX_BLOCKED_RE", defBlockedRE).MatchString(screen):
		return "blocked", false
	case reFromEnv("HERDR_TMUX_WORKING_RE", defWorkingRE).MatchString(screen):
		return "working", false
	}
	return "idle", reFromEnv("HERDR_TMUX_READY_RE", defReadyRE).MatchString(screen)
}

func (m *Mux) agentInfo(p pane, withReady bool) map[string]any {
	a := map[string]any{"pane_id": p.ID, "workspace_id": p.WS, "tab_id": p.Tab, "cwd": p.Cwd, "agent": p.Kind,
		"agent_session": map[string]any{"value": p.AgSess}}
	if p.Agent != "" {
		a["name"] = p.Agent
	}
	st, ready := "unknown", false
	if scr, err := m.visible(p.ID, statusLines); err == nil {
		st, ready = Status(scr)
	}
	a["agent_status"] = st
	if withReady {
		a["interactive_ready"] = ready
	}
	return a
}

func (m *Mux) agentList() int {
	ps, err := m.allPanes()
	if err != nil {
		return m.fail("server_error", err.Error())
	}
	as := []map[string]any{}
	for _, p := range ps {
		if p.alive() {
			as = append(as, m.agentInfo(p, false))
		}
	}
	return m.ok(map[string]any{"result": map[string]any{"agents": as}, "type": "agent_list"})
}

func (m *Mux) agentGet(target string) int {
	p, ok, err := m.find(target)
	if err != nil {
		return m.fail("server_error", err.Error())
	}
	if !ok || !p.alive() {
		return m.fail("agent_not_found", "agent が見つかりません: "+target)
	}
	return m.ok(map[string]any{"result": map[string]any{"agent": m.agentInfo(p, true), "type": "agent_info"}})
}

func (m *Mux) agentRename(target, name string) int {
	p, ok, err := m.find(target)
	if err != nil {
		return m.fail("server_error", err.Error())
	}
	if !ok {
		return m.fail("agent_not_found", "agent が見つかりません: "+target)
	}
	if code, msg := m.nameFree(name, p.ID); code != "" {
		return m.fail(code, msg)
	}
	return m.simple("agent_not_found", "set-option", "-p", "-t", p.ID, "@herdr_agent", name)
}

// nameFree は name を pane self の agent に付けてよいか。だめなら (エラーの code, 文言)。
// pane の ID と同じ形(% で始まる)の名前は、名前と ID の取り違えになるので使えない。
// 一覧を取れなければ確かめられないので断る。
func (m *Mux) nameFree(name, self string) (string, string) {
	if name == "" || strings.HasPrefix(name, "%") {
		return "usage", "agent の名前は空や % で始まるものにできません: " + name
	}
	ps, err := m.allPanes()
	if err != nil {
		return "server_error", err.Error()
	}
	for _, q := range ps {
		if q.Agent == name && q.alive() && q.ID != self {
			return "agent_name_taken", "同じ名前の agent が動いています: " + name + "(" + q.ID + ")"
		}
	}
	return "", ""
}

func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// sessionOf は起動の引数から会話の ID を決める(--resume / --session-id があればそれ)。
// Claude で ID の指定が無ければ、新しい ID を --session-id で渡して覚える(herdr の agent_session と同じ役目)。
func sessionOf(kind string, extra []string) (string, []string) {
	for i, a := range extra {
		for _, fl := range []string{"--resume", "-r", "--session-id"} {
			if a == fl && i+1 < len(extra) {
				return extra[i+1], extra
			}
			if v, ok := strings.CutPrefix(a, fl+"="); ok {
				return v, extra
			}
		}
		if a == "--continue" || a == "-c" {
			return "", extra
		}
	}
	if filepath.Base(kind) == "claude" {
		if id := newUUID(); id != "" {
			return id, append([]string{"--session-id", id}, extra...)
		}
	}
	return "", extra
}

// shellQuote は sh -c に渡す 1 語にする。
func shellQuote(s string) string {
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=:,@%+", r))
	}) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var reKind = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// agentStart は pane を agent に置き換える(tmux respawn-pane)。agent が終わったら pane はシェルに戻る。
// pane の環境に HERDR_PANE_ID(この pane)・HERDR_SESSION・HERDR_MUX=tmux・herdr の実体を入れ、tb が呼び出し元を確かめられるようにする。
func (m *Mux) agentStart(args []string) int {
	f, pos, err := flags(args)
	if err != nil {
		return m.usage(err.Error())
	}
	var extra []string
	for i, a := range pos {
		if a == "--" { // flags は -- から後をそのまま位置引数に残す
			pos, extra = pos[:i], pos[i+1:]
			break
		}
	}
	if len(pos) != 1 || f["pane"] == "" {
		return m.usage("agent start <名前> --kind K --pane P [-- 引数...]")
	}
	name, id, kind := pos[0], f["pane"], f["kind"]
	if kind == "" {
		kind = "claude"
	}
	if !reKind.MatchString(kind) {
		return m.usage("--kind は英数字と . _ - だけ: " + kind)
	}
	if code, msg := m.nameFree(name, id); code != "" {
		return m.fail(code, msg)
	}
	cwd, err := m.tmux(nil, "display-message", "-p", "-t", id, "#{pane_current_path}")
	if err != nil {
		return m.fail("pane_not_found", err.Error())
	}
	sess, extra := sessionOf(kind, extra)
	cmd := os.Getenv("HERDR_TMUX_CMD_" + strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(kind)))
	if cmd == "" {
		cmd = shellQuote(kind)
	}
	for _, a := range extra {
		cmd += " " + shellQuote(a)
	}
	// agent が終わってもシェルに戻して pane を残す(herdr と同じく、pane を閉じるのは pane close)
	run := newUUID()
	script := cmd + `; ` + shellQuote(tmuxBin()) + ` set-option -p -t "$TMUX_PANE" @herdr_exited ` + shellQuote(run) + ` 2>/dev/null; exec "${SHELL:-/bin/sh}" -l`
	a := []string{"respawn-pane", "-k", "-t", id, "-c", strings.TrimSpace(cwd),
		"-e", "HERDR_PANE_ID=" + id, "-e", "HERDR_SESSION=" + m.Session, "-e", "HERDR_MUX=tmux"}
	if b := kherdr.BinEnv(); b != "" {
		a = append(a, "-e", b)
	}
	if s := os.Getenv("HERDR_TMUX_SOCKET"); s != "" {
		a = append(a, "-e", "HERDR_TMUX_SOCKET="+s)
	}
	if b := os.Getenv("TB_HERDRCTL"); b != "" {
		a = append(a, "-e", "TB_HERDRCTL="+b)
	}
	// 先に印を付ける(起動した直後の agent list・get に載るように)
	for k, v := range map[string]string{"@herdr_agent": name, "@herdr_kind": kind, "@herdr_session": sess, "@herdr_run": run} {
		if _, err := m.tmux(nil, "set-option", "-p", "-t", id, k, v); err != nil {
			return m.fail("pane_not_found", err.Error())
		}
	}
	if _, err := m.tmux(nil, append(a, "/bin/sh", "-c", script)...); err != nil {
		return m.fail("agent_start_failed", err.Error())
	}
	return m.ok(map[string]any{"result": map[string]any{"agent": map[string]any{
		"pane_id": id, "name": name, "agent": kind, "agent_session": map[string]any{"value": sess}}}})
}

func (m *Mux) agentRead(args []string) int {
	f, pos, err := flags(args)
	if err != nil {
		return m.usage(err.Error())
	}
	if len(pos) != 1 {
		return m.usage("agent read <名前|PANE> [--lines N]")
	}
	n := 50
	if f["lines"] != "" {
		if n, err = strconv.Atoi(f["lines"]); err != nil || n <= 0 {
			return m.usage("--lines は正の整数: " + f["lines"])
		}
	}
	p, ok, err := m.find(pos[0])
	if err != nil {
		return m.fail("server_error", err.Error())
	}
	id := pos[0]
	if ok {
		id = p.ID
	}
	scr, err := m.capture(id, n)
	if err != nil {
		return m.fail("agent_not_found", err.Error())
	}
	if f["format"] == "json" {
		return m.ok(map[string]any{"result": map[string]any{"text": scr}})
	}
	fmt.Fprintln(m.Out, scr)
	return 0
}

// agentPrompt は本文を貼り付けて(複数行でも途中で送られないよう bracketed paste)Enter を送る。
func (m *Mux) agentPrompt(target, msg string) int {
	p, ok, err := m.find(target)
	if err != nil {
		return m.fail("server_error", err.Error())
	}
	if !ok || !p.alive() {
		return m.fail("agent_not_found", "agent が見つかりません: "+target)
	}
	// 同じ pane への送信は、貼り付けから Enter までを 1 つずつにする(別の pane へは並行してよい)。バッファも呼び出しごとに分ける
	unlock, err := m.lockPane(p.ID)
	if err != nil {
		return m.fail("prompt_failed", err.Error())
	}
	defer unlock()
	buf := "herdr-" + strings.TrimPrefix(p.ID, "%") + "-" + newUUID()
	if _, err := m.tmux([]byte(msg), "load-buffer", "-b", buf, "-"); err != nil {
		return m.fail("prompt_failed", err.Error())
	}
	if _, err := m.tmux(nil, "paste-buffer", "-p", "-d", "-b", buf, "-t", p.ID); err != nil {
		return m.fail("prompt_failed", err.Error())
	}
	time.Sleep(pasteDelay())
	if _, err := m.tmux(nil, "send-keys", "-t", p.ID, "Enter"); err != nil {
		return m.fail("prompt_failed", err.Error())
	}
	return m.ok(map[string]any{"result": map[string]any{"type": "ok"}})
}

var reLockKey = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// lockPane は pane ごとの排他(一時ディレクトリの .lock を O_EXCL で作り、持ち主の pid を書く)。
// 持ち主のプロセスがもういない lock だけを、止まった呼び出しの残りとして消す(送信中の lock は時間では消さない)。
// 30 秒待っても取れなければ失敗。
func (m *Mux) lockPane(id string) (func(), error) {
	key := reLockKey.ReplaceAllString(strings.Join(m.socketArgs(), "_")+"_"+id, "-")
	path := filepath.Join(os.TempDir(), "herdr-tmux-"+key+".lock")
	deadline := time.Now().Add(30 * time.Second)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprint(f, os.Getpid())
			f.Close()
			return func() { os.Remove(path) }, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		if lockStale(path) {
			os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("pane %s への送信が混み合っています(%s)", id, path)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// lockStale は lock の持ち主がもういないか。pid を書く前の作りかけ(空)は、少し古くなるまで持ち主がいるとみなす。
func lockStale(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		st, e := os.Stat(path)
		return e == nil && time.Since(st.ModTime()) > 5*time.Second
	}
	return !processAlive(pid)
}

func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

// pasteDelay は貼り付けから Enter までの間(HERDR_TMUX_PASTE_DELAY_MS、既定 150ms)。早すぎると貼り付けの途中で送られる。
func pasteDelay() time.Duration {
	if v, err := strconv.Atoi(os.Getenv("HERDR_TMUX_PASTE_DELAY_MS")); err == nil && v >= 0 {
		return time.Duration(v) * time.Millisecond
	}
	return 150 * time.Millisecond
}

func (m *Mux) agentSendKeys(target string, keys []string) int {
	p, ok, err := m.find(target)
	if err != nil {
		return m.fail("server_error", err.Error())
	}
	if !ok {
		return m.fail("agent_not_found", "agent が見つかりません: "+target)
	}
	return m.simple("agent_not_found", append([]string{"send-keys", "-t", p.ID}, keys...)...)
}

func lines(s string) []string {
	var r []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			r = append(r, l)
		}
	}
	return r
}
