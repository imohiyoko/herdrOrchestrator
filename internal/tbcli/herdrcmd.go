package tbcli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	appherdr "github.com/imohiyoko/herdrorchestrator/internal/app/herdr"
)

// tb herdr <対象> <動詞>: herdr の workspace と pane を見る・閉じる(サービス herdr。herdr を呼ぶのは internal/kernel/herdr だけ)。
// 閉じるのは agent も、シェル以外のプロセスも動いていない workspace / pane だけ(--force は無い)。agent は tb agent stop(保護・killable・未完了タスクを確かめる)で止める。
// 権限は入口(commands.tbl の herdr.workspace.close / herdr.pane.close。agent への既定 allow。agent が居ないことはここで必ず確かめる)。

var herdrVerbs2 = map[string]map[string]cmdFunc{
	"workspace": {"list": cmdHerdrWorkspaceList, "close": cmdHerdrWorkspaceClose},
	"pane":      {"close": cmdHerdrPaneClose},
}

var herdrService = service{name: "herdr", two: herdrVerbs2, help: herdrUsageText, twoNG: map[string]string{
	"workspace": "herdr workspace: 不明なサブコマンド %s(list / close)",
	"pane":      "herdr pane: 不明なサブコマンド %s(close)",
}}

func cmdHerdr(args []string, w, stderr io.Writer) error {
	return runService(herdrService, args, w, stderr)
}

const herdrUsageText = `tb herdr workspace list [--json]   herdr の workspace と、その中の agent
tb herdr workspace close <workspace_id>   workspace を閉じる(どの pane でも agent・プロセスが動いていれば閉じない)
tb herdr pane close <pane_id>   pane を閉じる(agent・プロセスが動いていれば閉じない)
`

func cmdHerdrWorkspaceList(args []string, w, stderr io.Writer) error {
	asJSON := false
	for _, a := range args {
		if a != "--json" {
			return usage("herdr workspace list: 不明な引数 %s", a)
		}
		asJSON = true
	}
	return herdrCall("herdr.workspace.list", appherdr.ListReq{JSON: asJSON}, w, stderr)
}

func cmdHerdrPaneClose(args []string, w, stderr io.Writer) error {
	id, err := closeArgs("pane", args)
	if err != nil {
		return err
	}
	return herdrCall("herdr.pane.close", appherdr.CloseReq{ID: id, Self: os.Getenv("HERDR_PANE_ID")}, w, stderr)
}

func cmdHerdrWorkspaceClose(args []string, w, stderr io.Writer) error {
	id, err := closeArgs("workspace", args)
	if err != nil {
		return err
	}
	return herdrCall("herdr.workspace.close", appherdr.CloseReq{ID: id, Self: os.Getenv("HERDR_PANE_ID")}, w, stderr)
}

// herdrCall は herdr の操作を人として呼び、Text を出す(閉じる先の確かめは API がする)。
func herdrCall(op string, in any, w, stderr io.Writer) error {
	db, err := openDB()
	if err != nil {
		return err
	}
	defer db.Close()
	var r appherdr.Result
	if err := callAppW(db, app.Human(), stderr, op, in, &r); err != nil {
		return err
	}
	if r.Pending != nil {
		return pendingExit(w, r.Pending)
	}
	fmt.Fprint(w, r.Text)
	return nil
}

// closeArgs は <id> を読む(--force は無い。agent が居る所は誰が実行しても閉じない)。
func closeArgs(what string, args []string) (string, error) {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return "", usage("herdr %s close <%s_id>", what, what)
	}
	id := args[0]
	if strings.ContainsAny(id, " \t\r\n") || len(id) > 128 {
		return "", usage("herdr %s close: id に使えない文字があります: %s", what, id)
	}
	return id, nil
}
