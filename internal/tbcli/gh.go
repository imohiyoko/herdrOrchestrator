package tbcli

import (
	"io"
	"os"

	appgh "github.com/imohiyoko/herdrorchestrator/internal/app/gh"
)

// cmdGh は tb gh <対象> <動詞>(GitHub の PR のコメント・レビューと、ほかの gh のコマンド。API の gh.run)。
func cmdGh(args []string, w, stderr io.Writer) error { return ghRun("gh", args, w, stderr) }

// cmdGit は tb git fetch|pull|push|clone|ls-remote(GitHub のリモート。API の gh.run)。
func cmdGit(args []string, w, stderr io.Writer) error { return ghRun("git", args, w, stderr) }

func ghRun(sub string, args []string, w, stderr io.Writer) error {
	if f, ok := w.(interface{ Flush() error }); ok {
		defer f.Flush()
	}
	db, err := openDB()
	if err != nil {
		return err
	}
	defer db.Close()
	var r appgh.RunResult
	if err := callAppCLI(db, w, stderr, os.Stdin, "gh.run", appgh.RunReq{Sub: sub, Args: args}, &r); err != nil {
		return err
	}
	return cliExit(r.Code, r.Message)
}
