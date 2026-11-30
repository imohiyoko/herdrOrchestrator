package tbcli

import (
	"fmt"
	"io"
	"strings"

	"github.com/imohiyoko/herdrorchestrator/internal/app/team"
)

const teamUsage = `tb team list [--json]   チームの一覧(指揮役・受付の条件・メンバーの数・チケットの数・設定の出どころ)
tb team show <名前> [--json]   チームの設定・メンバー(台帳の team か members で決まる)・チケットの数
tb team set <名前> [--shared] < 本文   チームの設定 team:<名前> を書く(人だけ。検査を通らない本文は書かない)
tb team rm <名前> [--shared]   チームの設定の行を消す(人だけ。台帳とチケットの team の値は残す)
本文は 1 行 1 つ <キー> = <値>: intake lead members model limits spawn routes notify roles(書き方は docs/adr/0004-teams-and-ticket-handoff.md)
`

// cmdTeam は tb team <サブコマンド>(ADR 0004 の段 3)。
func cmdTeam(args []string, w, stderr io.Writer) error {
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "", "help", "-h", "--help":
		fmt.Fprint(w, teamUsage)
		if sub == "" {
			return &exit{exitUsage, ""}
		}
		return nil
	case "list", "show", "set", "rm":
	default:
		return usage("team: 不明なサブコマンド %s(list show set rm)", sub)
	}
	var name string
	var js, shared bool
	for _, a := range args[1:] {
		switch {
		case a == "--json" && (sub == "list" || sub == "show"):
			js = true
		case a == "--shared" && (sub == "set" || sub == "rm"):
			shared = true
		case strings.HasPrefix(a, "-"):
			return usage("team %s: 不明な引数 %s", sub, a)
		case name == "" && sub != "list":
			name = a
		default:
			return usage("team %s: 引数が多すぎます: %s", sub, a)
		}
	}
	if sub != "list" && name == "" {
		return usage("team %s <名前>", sub)
	}
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	switch sub {
	case "list", "show":
		var r team.TextResult
		var in any = team.ListReq{JSON: js}
		if sub == "show" {
			in = team.ShowReq{Name: name, JSON: js}
		}
		if err := callApp(db, "tb team "+sub, "team."+sub, in, &r); err != nil {
			return err
		}
		fmt.Fprint(w, r.Text)
		return nil
	}
	if err := requireHuman("tb team " + sub); err != nil {
		return err
	}
	var r team.Result
	if sub == "set" {
		if stdinIsTTY() {
			return usage("team set <名前>: 本文は標準入力から渡す(例: tb team set %s < team-%s.conf)", name, name)
		}
		body, err := readStdin()
		if err != nil {
			return err
		}
		if err := callApp(db, "tb team set", "team.set", team.SetReq{Name: name, Body: body, Shared: shared}, &r); err != nil {
			return err
		}
	} else if err := callApp(db, "tb team rm", "team.rm", team.RmReq{Name: name, Shared: shared}, &r); err != nil {
		return err
	}
	if r.Pending != nil {
		return pendingExit(w, r.Pending)
	}
	fmt.Fprintf(w, "team:%s: %s\n", r.Name, r.Source)
	return nil
}
