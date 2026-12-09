package agent

import (
	"context"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/agents"
	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

// 役割の定義の一覧(Web UI のロールの画面が読む)。名前・出どころ・本文を型のある項目で返す。
// tb role-list と同じ並び(_common、@map、役割名のバイト順)で、定義の無い _common / @map は出さない。

// RoleDef は役割の定義 1 件。Src は db:<セッション> / db:* / file:<パス>。
type RoleDef struct {
	Name string `api:"name" json:"name"`
	Src  string `api:"src" json:"src"`
	Body string `api:"body" json:"body"`
}

// RoleDefsResult は agent.role.defs の結果。
type RoleDefsResult struct {
	Roles []RoleDef `api:"roles,optional" json:"roles"`
}

func roleDefsOp(env *app.Env) app.Op {
	pass := func(context.Context, *app.Env, string, any) app.Decision { return app.Decision{} }
	return app.Query(env, "agent.role.defs", pass,
		func(_ context.Context, _ struct{}) (RoleDefsResult, error) {
			return withDB(env, func(db *store.DB) (RoleDefsResult, error) {
				r := agents.NewRoles(db.DB, db.Session)
				var out RoleDefsResult
				for _, n := range append([]string{"_common", "@map"}, r.List()...) {
					if body, src, ok := r.LookupSrc(n); ok {
						out.Roles = append(out.Roles, RoleDef{Name: n, Src: src, Body: body})
					}
				}
				return out, nil
			})
		},
		define.Doc("役割の定義の名前・出どころ・本文(tb role-list の項目つき版。_common と map も出す)"),
		define.Authz("cmd:agent:role-list"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("GET /v1/role-defs"),
	)
}
