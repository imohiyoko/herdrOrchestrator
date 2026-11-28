// Package herdr は herdr の workspace と pane を見る・閉じる操作のアプリケーション API(ADR 0008。tb のサービス herdr)。
// 閉じるのは agent も、シェル以外のプロセスも動いていない workspace / pane だけ(--force は無い)。agent は tb agent stop(保護・killable・未完了タスクを確かめる)で止める。
// herdr を呼ぶのは internal/kernel/herdr だけ。
package herdr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/app/agent"
	kherdr "github.com/imohiyoko/herdrorchestrator/internal/kernel/herdr"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/identity"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/util"
)

// ListReq は herdr.workspace.list の入力。
type ListReq struct {
	JSON bool `api:"json,optional"`
}

// CloseReq は herdr.workspace.close / herdr.pane.close の入力。ID は閉じる workspace / pane。
// Self は呼び手の pane(自分の pane と、それがある workspace は閉じない。pane の外なら空)。
type CloseReq struct {
	ID   string `api:"id,path"`
	Self string `api:"self,optional"`
}

// Result は tb が標準出力に出す文字列。
type Result struct {
	Text    string       `api:"text" json:"text"`
	Pending *app.Pending `api:"pending,optional" json:"pending,omitempty"`
}

// SetPending は app.PendingSetter。
func (r *Result) SetPending(p *app.Pending) { r.Pending = p }

// Ops は herdr の操作。
func Ops(env *app.Env) []app.Op {
	pass := func(context.Context, *app.Env, string, any) app.Decision { return app.Decision{} }
	list := app.Query(env, "herdr.workspace.list", pass,
		func(_ context.Context, in ListReq) (Result, error) {
			return run(env, func(db *store.DB, w io.Writer) error { return workspaceList(db, in.JSON, w) })
		},
		define.Doc("herdr の workspace と、その中の agent(tb herdr workspace list)"),
		define.Authz("cmd:herdr:workspace-list"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("GET /v1/herdr/workspaces"),
	)
	closeOp := func(what string, f func(*store.DB, string, string, io.Writer) error) app.Op {
		return app.Command(env, "herdr."+what+".close", app.Entry("cmd:herdr:"+what+"-close", "tb herdr "+what+" close"),
			func(_ context.Context, in CloseReq) (Result, error) {
				if !ValidID(in.ID) {
					return Result{}, define.Errorf(define.CodeInvalidArgument, "herdr %s close: id に使えない文字があります: %s", what, in.ID)
				}
				return run(env, func(db *store.DB, w io.Writer) error { return f(db, in.ID, in.Self, w) })
			},
			define.Doc("herdr の "+what+" を閉じる(tb herdr "+what+" close。agent・プロセスが動いていれば閉じない)"),
			define.Authz("cmd:herdr:"+what+"-close"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("POST /v1/herdr/"+what+"s/{id}/close"),
		)
	}
	return []app.Op{list, closeOp("workspace", workspaceClose), closeOp("pane", paneClose)}
}

// ValidID は閉じる先の id(空白を含まず 128 字以内、- で始まらない)。
func ValidID(id string) bool {
	return id != "" && !strings.HasPrefix(id, "-") && !strings.ContainsAny(id, " \t\r\n") && len(id) <= 128
}

func run(env *app.Env, f func(*store.DB, io.Writer) error) (Result, error) {
	db, done, err := env.DB()
	if err != nil {
		return Result{}, define.Errorf(define.CodeInternal, "%s", err.Error())
	}
	defer done()
	var b bytes.Buffer
	if err := f(db, &b); err != nil {
		return Result{}, err
	}
	return Result{Text: b.String()}, nil
}

// unavailable は herdr を呼べない・読めない(tb は 11)。refused は閉じない理由(tb は 1)。
func unavailable(msg string) error {
	return &define.Error{Code: define.CodeUnavailable, Message: msg, Reasons: []string{agent.ReasonHerdrUnavailable}}
}

func refused(msg string) error { return define.Errorf(define.CodeFailedPrecondition, "%s", msg) }

// herdrAgent は herdr agent list の 1 件(閉じる前の確かめに使う項目)。
type herdrAgent struct {
	name, pane, ws string
}

// herdrLive は herdr agent list を読んで台帳と同期する。読めなければ閉じない(fail-closed)。
func herdrLive(db *store.DB) ([]herdrAgent, error) {
	if err := agent.SyncLive(db); err != nil {
		return nil, unavailable("herdr agent list に失敗しました(agent が居るか確かめられないので閉じません)")
	}
	out, err := kherdr.Call("agent", "list")
	if err != nil {
		return nil, unavailable("herdr agent list に失敗しました(agent が居るか確かめられないので閉じません)")
	}
	var r struct {
		Result struct {
			Agents []map[string]any `json:"agents"`
		} `json:"result"`
	}
	if json.Unmarshal(out, &r) != nil || r.Result.Agents == nil { // 読めない一覧を「agent はいない」と取らない
		return nil, unavailable("herdr agent list を読めません(agent が居るか確かめられないので閉じません)")
	}
	var as []herdrAgent
	for _, a := range r.Result.Agents {
		s := func(k string) string { v, _ := a[k].(string); return v }
		as = append(as, herdrAgent{name: s("name"), pane: s("pane_id"), ws: s("workspace_id")})
	}
	return as, nil
}

// herdrWorkspaces は herdr workspace list の (id, label)。
func herdrWorkspaces() ([][2]string, error) {
	out, err := kherdr.Call("workspace", "list")
	if err != nil {
		return nil, unavailable("herdr workspace list に失敗しました")
	}
	var r struct {
		Result struct {
			Workspaces []map[string]any `json:"workspaces"`
		} `json:"result"`
	}
	if json.Unmarshal(out, &r) != nil || r.Result.Workspaces == nil {
		return nil, unavailable("herdr workspace list を読めません")
	}
	var ws [][2]string
	for _, x := range r.Result.Workspaces {
		id, _ := x["workspace_id"].(string)
		l, _ := x["label"].(string)
		ws = append(ws, [2]string{id, l})
	}
	return ws, nil
}

func agentLabel(a herdrAgent) string {
	if a.name != "" {
		return a.name
	}
	return "(名前なし。pane " + a.pane + ")"
}

// refuseAgents は、閉じる先に agent が 1 つでも居れば理由を返す(名前の有無に関わらず)。
func refuseAgents(where string, in []herdrAgent) error {
	if len(in) == 0 {
		return nil
	}
	var names []string
	for _, a := range in {
		names = append(names, agentLabel(a))
	}
	return refused(where + " では agent " + strings.Join(names, ",") + " が動いているので閉じません。agent は tb agent stop <名前> で止めてから閉じます")
}

// workspacePanes は herdr pane list --workspace の pane_id。読めなければ閉じない。
func workspacePanes(id string) ([]string, error) {
	out, err := kherdr.Call("pane", "list", "--workspace", id)
	if err != nil {
		return nil, unavailable("herdr pane list に失敗しました(workspace " + id + " の pane で何か動いているか確かめられないので閉じません)")
	}
	var r struct {
		Result struct {
			Panes []map[string]any `json:"panes"`
		} `json:"result"`
	}
	if json.Unmarshal(out, &r) != nil || r.Result.Panes == nil {
		return nil, unavailable("herdr pane list を読めません(workspace " + id + " の pane で何か動いているか確かめられないので閉じません)")
	}
	var ps []string
	for _, p := range r.Result.Panes {
		pid, _ := p["pane_id"].(string)
		if pid == "" {
			return nil, unavailable("herdr pane list に pane_id の無い pane があります(確かめられないので閉じません)")
		}
		if w, ok := p["workspace_id"].(string); ok && w != id {
			continue
		}
		ps = append(ps, pid)
	}
	return ps, nil
}

// paneBusy は、pane でシェル以外のものが動いていれば理由を返す(agent でなくても。ビルド・サーバ・エディタ・背景のジョブなど)。
// 見るのは herdr pane process-info の前面のプロセスと、ps で見たシェル(shell_pid)の子孫。どちらかを確かめられなければ閉じない。
func paneBusy(pane string) error {
	out, err := kherdr.Call("pane", "process-info", "--pane", pane)
	if err != nil {
		return unavailable("herdr pane process-info に失敗しました(pane " + pane + " で何か動いているか確かめられないので閉じません)")
	}
	var r struct {
		Result struct {
			ProcessInfo struct {
				ShellPID *int               `json:"shell_pid"`
				FG       *[]json.RawMessage `json:"foreground_processes"`
			} `json:"process_info"`
		} `json:"result"`
	}
	if json.Unmarshal(out, &r) != nil || r.Result.ProcessInfo.ShellPID == nil || r.Result.ProcessInfo.FG == nil {
		return refused("pane " + pane + " のプロセスの情報を読めません(何か動いているか確かめられないので閉じません)")
	}
	shell := *r.Result.ProcessInfo.ShellPID
	var busy []string
	for _, raw := range *r.Result.ProcessInfo.FG {
		pid, name := fgProc(raw)
		if pid != 0 && pid == shell {
			continue // 前面がシェル自身 = 何も動いていない
		}
		busy = append(busy, name)
	}
	kids, ok := identity.Descendants(shell)
	if !ok {
		return refused("プロセスの一覧(ps)を読めないため、pane " + pane + " のシェルの下で何か動いているか確かめられません。閉じません")
	}
	sort.Strings(kids)
	busy = append(busy, kids...)
	if len(busy) > 0 {
		return refused("pane " + pane + " ではプロセスが動いているので閉じません(" + util.Oneline(strings.Join(busy, ", "), 200) + ")。終わらせてから閉じます")
	}
	return nil
}

// fgProc は foreground_processes の 1 件(数か、pid と name / command を持つ形)から pid と表示名。
func fgProc(raw json.RawMessage) (int, string) {
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return n, strconv.Itoa(n)
	}
	var o map[string]any
	if json.Unmarshal(raw, &o) != nil {
		return 0, util.Oneline(string(raw), 60)
	}
	pid := 0
	if f, ok := o["pid"].(float64); ok {
		pid = int(f)
	}
	name := ""
	for _, k := range []string{"name", "command", "comm", "cmdline"} {
		if v, ok := o[k].(string); ok && v != "" {
			name = v
			break
		}
	}
	return pid, strings.TrimSpace(strconv.Itoa(pid) + " " + name)
}

func workspaceList(db *store.DB, asJSON bool, w io.Writer) error {
	ws, err := herdrWorkspaces()
	if err != nil {
		return err
	}
	live, _ := herdrLive(db) // 一覧は agent が読めなくても出す(agents は空)
	for _, x := range ws {
		var names []string
		for _, a := range live {
			if a.ws != "" && a.ws == x[0] {
				names = append(names, agentLabel(a))
			}
		}
		if asJSON {
			arr := make([]string, len(names))
			for i, n := range names {
				arr[i] = util.JQString(n)
			}
			fmt.Fprintf(w, `{"workspace_id":%s,"label":%s,"agents":[%s]}`+"\n", util.JQString(x[0]), util.JQString(x[1]), strings.Join(arr, ","))
			continue
		}
		a := "-"
		if len(names) > 0 {
			a = strings.Join(names, ",")
		}
		fmt.Fprintf(w, "%s\t%s\tagents: %s\n", x[0], util.Oneline(x[1], 80), a)
	}
	return nil
}

func paneClose(db *store.DB, pane, self string, w io.Writer) error {
	if pane == self {
		return refused(fmt.Sprintf("自分の pane(%s)は閉じません", pane))
	}
	live, err := herdrLive(db)
	if err != nil {
		return err
	}
	var in []herdrAgent
	for _, a := range live {
		if a.pane == "" {
			// どの pane に居るか分からない agent が居ると、閉じる先に居ないと言い切れない
			return refused("herdr agent list に pane_id の無い agent(" + agentLabel(a) + ")が居るため、pane " + pane + " に agent が居ないと確かめられません。閉じません")
		}
		if a.pane == pane {
			in = append(in, a)
		}
	}
	reg := agent.RunningAt(db, pane) // 台帳で動作中の agent の pane(同期の後も running なら守る)
	if reg != "" && len(in) == 0 {
		in = append(in, herdrAgent{name: reg, pane: pane})
	}
	if err := refuseAgents("pane "+pane, in); err != nil {
		return err
	}
	if err := paneBusy(pane); err != nil {
		return err
	}
	if out, err := kherdr.CallCombined("pane", "close", pane); err != nil {
		return unavailable("pane " + pane + " を閉じられません(" + util.Oneline(string(out), 200) + ")")
	}
	fmt.Fprintf(w, "pane %s closed\n", pane)
	return nil
}

func workspaceClose(db *store.DB, id, self string, w io.Writer) error {
	ws, err := herdrWorkspaces()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(ws, func(x [2]string) bool { return x[0] == id }) {
		return refused(fmt.Sprintf("workspace %s はありません(tb herdr workspace list で一覧)", id))
	}
	live, err := herdrLive(db)
	if err != nil {
		return err
	}
	var in []herdrAgent
	for _, a := range live {
		if a.ws == "" {
			// どの workspace に居るか分からない agent が居ると、閉じる先に居ないと言い切れない
			return refused("herdr agent list に workspace_id の無い agent(" + agentLabel(a) + ")が居るため、workspace " + id + " に agent が居ないと確かめられません。閉じません")
		}
		if a.ws == id {
			if self != "" && a.pane == self {
				return refused(fmt.Sprintf("自分の pane(%s)がある workspace %s は閉じません", self, id))
			}
			in = append(in, a)
		}
	}
	if err := refuseAgents("workspace "+id, in); err != nil {
		return err
	}
	panes, err := workspacePanes(id)
	if err != nil {
		return err
	}
	for _, p := range panes {
		if self != "" && p == self {
			return refused(fmt.Sprintf("自分の pane(%s)がある workspace %s は閉じません", self, id))
		}
		if err := paneBusy(p); err != nil {
			return err
		}
	}
	if out, err := kherdr.CallCombined("workspace", "close", id); err != nil {
		return unavailable("workspace " + id + " を閉じられません(" + util.Oneline(string(out), 200) + ")")
	}
	fmt.Fprintf(w, "workspace %s closed\n", id)
	return nil
}

// Bin は herdr の実体の場所(Web UI が herdr を子として動かすときも同じものを使う)。
func Bin() string { return kherdr.Bin() }
