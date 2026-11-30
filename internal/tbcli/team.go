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
tb team ask <名前> --title T [-p P] [--type T] [--priority P] [--desc D] [--label L ...] [--parent T-..]   チームの受付にチケットを作って頼む
tb team assign <T-..> <agent>   チームのチケットの担当を決める(人とそのチームの lead だけ)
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
	case "ask":
		return cmdTeamAsk(args[1:], w, stderr)
	case "assign":
		return cmdTeamAssign(args[1:], w, stderr)
	default:
		return usage("team: 不明なサブコマンド %s(list show set rm ask assign)", sub)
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

// cmdTeamAsk は tb team ask <チーム> --title T ...(ADR 0004 の段 4)。
func cmdTeamAsk(args []string, w, stderr io.Writer) error {
	const use = "team ask <名前> --title T [-p P] [--type T] [--priority P] [--desc D] [--label L ...] [--parent T-..]"
	if len(args) < 1 || strings.HasPrefix(args[0], "-") {
		return usage(use)
	}
	in := team.AskReq{Team: args[0]}
	for i := 1; i < len(args); i++ {
		a := args[i]
		var dst *string
		switch a {
		case "--title", "-t":
			dst = &in.Title
		case "-p", "--project":
			dst = &in.Project
		case "--type":
			dst = &in.Type
		case "--priority":
			dst = &in.Priority
		case "--desc":
			dst = &in.Desc
		case "--parent":
			dst = &in.Parent
		case "--label":
			if i+1 >= len(args) {
				return usage("%s に値が必要です", a)
			}
			in.Labels = append(in.Labels, args[i+1])
			i++
			continue
		default:
			return usage("team ask: 不明な引数 %s", a)
		}
		if i+1 >= len(args) {
			return usage("%s に値が必要です", a)
		}
		*dst = args[i+1]
		i++
	}
	if in.Title == "" {
		return usage(use)
	}
	db, _, err := openWrite(stderr) // 履歴(task_events)のトリガー。変えた者は pane から引いた agent 名
	if err != nil {
		return err
	}
	defer db.Close()
	if err := eventActorResolve(db); err != nil {
		return err
	}
	var r team.AskResult
	if err := callApp(db, "tb team ask", "team.ask", in, &r); err != nil {
		return err
	}
	if r.Pending != nil {
		return pendingExit(w, r.Pending)
	}
	fmt.Fprintln(w, r.ID)
	fmt.Fprintln(stderr, "tb: "+r.Text)
	return nil
}

// cmdTeamAssign は tb team assign <T-..> <agent>。
func cmdTeamAssign(args []string, w, stderr io.Writer) error {
	if len(args) != 2 || strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[1], "-") {
		return usage("team assign <T-..> <agent>")
	}
	db, _, err := openWrite(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := eventActorResolve(db); err != nil {
		return err
	}
	var r team.AskResult
	if err := callApp(db, "tb team assign", "team.assign", team.AssignReq{ID: args[0], Agent: args[1]}, &r); err != nil {
		return err
	}
	if r.Pending != nil {
		return pendingExit(w, r.Pending)
	}
	fmt.Fprintln(w, r.Text)
	return nil
}
