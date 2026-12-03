package agent

// 役割の配布と読み出し(tb role-context / role-broadcast / role-show / role-list / roles)。ADR 0008。
// 役割の本文と版は internal/agents が組み立てる。渡した版は role_briefings に残し、同じ版を同じ会話に二度渡さない。

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/agents"
	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/herdr"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/jv"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/transport"
)

// NameRE は agent 名(英小文字で始まり、英小文字・数字・_・- の 32 字以内)。
var NameRE = agents.NameRE

// ValidRoleKey は役割名(英数字・_ で始まり、英数字と . _ - の 64 字以内)か @map か。
func ValidRoleKey(name string) bool {
	_, ok := agents.KeyOf(name)
	return ok
}

// SyncLive は herdr agent list を読んで台帳と同期する(読めなければ err)。
func SyncLive(db *store.DB) error {
	_, err := agents.SyncLive(db.DB, db.Session)
	return err
}

// RoleContextReq は agent.role.context の入力(SessionStart hook)。Source は startup / resume / clear / compact。
type RoleContextReq struct {
	Name      string `api:"name"`
	Source    string `api:"source"`
	SessionID string `api:"session_id"`
}

// RoleContextResult は hook に渡す役割の本文(渡さないときは空)。
type RoleContextResult struct {
	Context string `api:"context,optional" json:"context,omitempty"`
}

// RoleShowReq は agent.role.show の入力。
type RoleShowReq struct {
	Name string `api:"name,path"`
}

// RolesReq は agent.roles の入力。
type RolesReq struct {
	JSON bool `api:"json,optional"`
}

// RoleBroadcastReq は agent.role.broadcast の入力(Names が空なら動いている全員)。
type RoleBroadcastReq struct {
	Names []string `api:"names,optional"`
}

// RoleTextResult は役割の読み出しの結果。Text は tb が標準出力に出す文字列。
// Code は tb の終了コード(role-broadcast: 0 / 10 使用中で送れなかった agent がある / 11 送信失敗がある)。
type RoleTextResult struct {
	Text    string       `api:"text" json:"text"`
	Code    int          `api:"code,optional" json:"code,omitempty"`
	Pending *app.Pending `api:"pending,optional" json:"pending,omitempty"`
}

// SetPending は app.PendingSetter。
func (r *RoleTextResult) SetPending(p *app.Pending) { r.Pending = p }

func briefOps(env *app.Env) []app.Op {
	pass := func(context.Context, *app.Env, string, any) app.Decision { return app.Decision{} }
	ctxOp := app.Command(env, "agent.role.context", pass,
		func(_ context.Context, in RoleContextReq) (RoleContextResult, error) {
			return withDB(env, func(db *store.DB) (RoleContextResult, error) {
				ro, ok := agents.NewRoles(db.DB, db.Session).LoadRole(in.Name)
				if !ok {
					return RoleContextResult{}, nil
				}
				if h, _ := agents.LastBriefedHash(db.DB, in.SessionID); in.Source == "resume" && h == ro.Hash { // 同じ会話の再開で同じ版は渡し済み
					return RoleContextResult{}, nil
				}
				_ = agents.RecordBriefing(db.DB, db.Session, in.SessionID, in.Name, ro.Label, ro.Hash, in.Source, "hook")
				return RoleContextResult{Context: ro.Text}, nil
			})
		},
		define.Doc("会話の始まりに渡す役割の本文(tb role-context。SessionStart hook から。渡したら記録する)"),
		define.Authz("cmd:agent:role-context"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("POST /v1/role-context"),
	)
	show := app.Query(env, "agent.role.show", pass,
		func(_ context.Context, in RoleShowReq) (RoleTextResult, error) {
			return withDB(env, func(db *store.DB) (RoleTextResult, error) {
				ro, ok := agents.NewRoles(db.DB, db.Session).LoadRole(in.Name)
				if !ok {
					return RoleTextResult{}, define.Errorf(define.CodeNotFound, "%s に渡す役割がありません", in.Name)
				}
				return RoleTextResult{Text: ro.Text + "\n"}, nil
			})
		},
		define.Doc("その agent に渡す役割の本文(tb role-show)"),
		define.Authz("cmd:agent:role-show"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("GET /v1/roles/{name}"),
	)
	list := app.Query(env, "agent.role.list", pass,
		func(_ context.Context, _ struct{}) (RoleTextResult, error) {
			return withDB(env, func(db *store.DB) (RoleTextResult, error) {
				var b strings.Builder
				r := agents.NewRoles(db.DB, db.Session)
				for _, n := range append([]string{"_common", "@map"}, r.List()...) {
					if _, src, ok := r.LookupSrc(n); ok {
						fmt.Fprintf(&b, "%s\t%s\n", n, src)
					}
				}
				return RoleTextResult{Text: b.String()}, nil
			})
		},
		define.Doc("役割名と出どころ(tb role-list。_common と map も出す)"),
		define.Authz("cmd:agent:role-list"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("GET /v1/roles"),
	)
	roles := app.Query(env, "agent.roles", pass,
		func(_ context.Context, in RolesReq) (RoleTextResult, error) {
			live, err := liveAgents()
			if err != nil {
				return RoleTextResult{}, err
			}
			return withDB(env, func(db *store.DB) (RoleTextResult, error) {
				var b strings.Builder
				rolesText(db, live, in.JSON, &b)
				return RoleTextResult{Text: b.String()}, nil
			})
		},
		define.Doc("動いている agent ごとの役割と、渡した版が最新か(tb roles)"),
		define.Authz("cmd:agent:role-list"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("GET /v1/role-briefings"),
	)
	broadcast := app.Command(env, "agent.role.broadcast", app.Entry("cmd:agent:role-broadcast", "tb role-broadcast"),
		func(_ context.Context, in RoleBroadcastReq) (RoleTextResult, error) {
			live, err := liveAgents()
			if err != nil {
				return RoleTextResult{}, err
			}
			return withDB(env, func(db *store.DB) (RoleTextResult, error) {
				var b strings.Builder
				code := broadcast(db, live, in.Names, &b)
				return RoleTextResult{Text: b.String(), Code: code}, nil
			})
		},
		define.Doc("動いている agent に役割の更新を知らせる(tb role-broadcast。同じ版を渡し済みなら飛ばす)"),
		define.Authz("cmd:agent:role-broadcast"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("POST /v1/role-broadcast"),
	)
	return []app.Op{ctxOp, show, list, roles, broadcast, roleDefsOp(env)}
}

// liveAgent は roles / role-broadcast が読む herdr agent list の 1 件。
type liveAgent struct{ pane, name, sess string }

func liveAgents() ([]liveAgent, error) {
	as, err := herdr.Agents()
	if err != nil {
		return nil, define.Errorf(define.CodeUnavailable, "herdr agent list に失敗しました")
	}
	clean := strings.NewReplacer("\x1f", " ", "\n", " ")
	var out []liveAgent
	for _, a := range as {
		out = append(out, liveAgent{clean.Replace(a.PaneID), clean.Replace(a.Name), clean.Replace(a.AgentSession.Value)})
	}
	return out, nil
}

func broadcast(db *store.DB, live []liveAgent, names []string, w io.Writer) int {
	only := " " + strings.Join(names, " ") + " "
	rc := 0
	for _, a := range live {
		if a.name == "" || (len(names) > 0 && !strings.Contains(only, " "+a.name+" ")) {
			continue
		}
		ro, ok := agents.NewRoles(db.DB, db.Session).LoadRole(a.name)
		if !ok {
			fmt.Fprintf(w, "skip %s (役割ファイルなし)\n", a.name)
			continue
		}
		if a.sess != "" {
			if h, _ := agents.LastBriefedHash(db.DB, a.sess); h == ro.Hash {
				fmt.Fprintf(w, "skip %s (渡し済み %s)\n", a.name, ro.Hash[:12])
				continue
			}
		}
		msg := fmt.Sprintf("[role-update / tb] あなた(%s)の役割が更新されました(版 %s、%s)。tb role-show で読み直し、以後はこれに従ってください", a.name, ro.Hash[:12], ro.Label)
		if r := transport.Send(db.DB, db.Session, a.name, msg, "role:"+a.name, "role", io.Discard); r != transport.Sent {
			fmt.Fprintf(w, "pending %s (宛先が使用中か送信失敗。あとで再実行)\n", a.name)
			if r > rc {
				rc = r
			}
			continue
		}
		if a.sess != "" {
			_ = agents.RecordBriefing(db.DB, db.Session, a.sess, a.name, ro.Label, ro.Hash, "broadcast", "broadcast")
		}
		fmt.Fprintf(w, "sent %s (%s)\n", a.name, ro.Hash[:12])
	}
	return rc
}

func rolesText(db *store.DB, live []liveAgent, json bool, w io.Writer) {
	for _, a := range live {
		if a.name == "" {
			continue
		}
		last, at, state := "", "", "no-role"
		ro, ok := agents.NewRoles(db.DB, db.Session).LoadRole(a.name)
		if ok {
			if a.sess != "" {
				last, at = agents.LastBriefedHash(db.DB, a.sess)
			}
			switch {
			case last == "":
				state = "never"
			case last == ro.Hash:
				state = "current"
			default:
				state = "outdated"
			}
		}
		h := ro.Hash
		if len(h) > 12 {
			h = h[:12]
		}
		if json {
			var b any
			if at != "" {
				b = at
			}
			fmt.Fprintln(w, jv.Compact(jv.Obj{{K: "name", V: a.name}, {K: "pane", V: a.pane}, {K: "role_file", V: ro.Label},
				{K: "version", V: h}, {K: "state", V: state}, {K: "briefed_at", V: b}}))
		} else {
			if at == "" {
				at = "-"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", a.name, ro.Label, h, state, at)
		}
	}
}

// RoleBody は役割の定義の今の本文(tb role-edit がエディタに渡す。無ければ false)。
func RoleBody(db *store.DB, name string) (string, bool) {
	return agents.NewRoles(db.DB, db.Session).Lookup(name)
}
