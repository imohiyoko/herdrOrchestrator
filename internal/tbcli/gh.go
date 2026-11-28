package tbcli

import (
	"io"
	"os"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	appgh "github.com/imohiyoko/herdrorchestrator/internal/app/gh"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

// cmdGh は tb gh <対象> <動詞>(GitHub の PR のコメント・レビューと、ほかの gh のコマンド。API の gh.run)。
func cmdGh(args []string, w, stderr io.Writer) error { return ghRun("gh", args, w, stderr) }

// cmdGit は tb git fetch|pull|push|clone|ls-remote(GitHub のリモート。API の gh.run)。
func cmdGit(args []string, w, stderr io.Writer) error { return ghRun("git", args, w, stderr) }

func ghRun(sub string, args []string, w, stderr io.Writer) error {
	if f, ok := w.(interface{ Flush() error }); ok {
		defer f.Flush()
	}
	// DB は判定のときだけ開いて閉じる(使い方の誤りや help では開かない。長い git clone などの間は持たない)
	env := appEnv(nil, stderr)
	env.Out, env.In = w, os.Stdin
	env.DB = func() (*store.DB, func(), error) {
		db, err := openDB()
		if err != nil {
			return nil, func() {}, err
		}
		return db, func() { db.Close() }, nil
	}
	var r appgh.RunResult
	if err := callAppEnv(env, app.Human(), "gh.run", appgh.RunReq{Sub: sub, Args: args}, &r); err != nil {
		return err
	}
	if r.Pending != nil {
		return pendingExit(w, r.Pending)
	}
	return cliExit(r.Code, r.Message)
}
