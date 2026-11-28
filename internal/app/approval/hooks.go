package approval

import (
	"database/sql"
	"fmt"
	"io"

	"github.com/imohiyoko/herdrorchestrator/internal/agents"
	japproval "github.com/imohiyoko/herdrorchestrator/internal/approval"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/perms"
)

// InstallHooks は権限の判定が役割と上下の関係を引く関数を perms に差し込む(tb の入口が起動のたびに呼ぶ)。
// 判定の警告(設定の読めない行など)は warn に出す。
func InstallHooks(warn io.Writer) {
	perms.NameMatch = func(db *sql.DB, session, name, pat string) int { return agents.NewRoles(db, session).Match(name, pat) }
	perms.RelMatch = func(db *sql.DB, session, a, b, rel string) int {
		return japproval.NewJudge(db, session).Relation(a, b, rel)
	}
	japproval.Warn = func(msg string) { fmt.Fprintln(warn, msg) }
}
