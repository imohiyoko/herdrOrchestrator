package tbcli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	appconfig "github.com/imohiyoko/herdrorchestrator/internal/app/config"
	appproposal "github.com/imohiyoko/herdrorchestrator/internal/app/proposal"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/identity"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

const proposalUsage = `tb proposal add --role <roles のファイル|-> --title T (--text X|--text-file F)   改善提案を設定役へ送る
tb proposal list [--status open|applied|rejected]
tb proposal show P-<n>
tb proposal resolve P-<n> --status applied|rejected [--note N]   設定役か人だけ
(古い名前 tb proposal --role ... / tb proposals / tb proposal-resolve も同じに使える)
`

var (
	rePNo   = regexp.MustCompile(`^P-[0-9]+$`)
	reRole  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}(\.md|\.conf)?$|^-$`)
	exitLbl = 3 // resolve_label に失敗(報告者を特定できない)
)

// blank は core.sh の blank(ASCII の空白だけなら真)。
func blank(s string) bool { return strings.TrimFunc(s, appconfig.IsSpace) == "" }

// label は resolve_label。失敗したら理由を stderr に出して 3。
func label(db *store.DB, stderr io.Writer) (identity.Label, error) {
	l, msg, ok := identity.ResolveLabel(func(code, def string) string { return appconfig.Msg(db.DB, db.Session, code, def) })
	if !ok {
		fmt.Fprintln(stderr, msg)
		return l, &exit{exitLbl, ""}
	}
	return l, nil
}

// cmdProposal は tb proposal <サブコマンド>(古い形 tb proposal --role ... も)。legacy は古い名前(proposals / proposal-resolve)。
func cmdProposal(args []string, w, stderr io.Writer, legacy string) error {
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	switch legacy {
	case "proposals":
		return proposalsLegacy(db, args, w)
	case "proposal-resolve":
		return proposalResolve(db, args, w, stderr)
	}
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}
	if strings.HasPrefix(sub, "--") && sub != "--help" { // 古い形: tb proposal --role ...
		return proposalAdd(db, args, w, stderr)
	}
	if len(args) > 0 {
		args = args[1:]
	}
	switch sub {
	case "add":
		return proposalAdd(db, args, w, stderr)
	case "list":
		if len(args) > 0 && args[0] != "--status" {
			return usage("proposal list: 不明な引数 %s", args[0])
		}
		return proposalsLegacy(db, args, w)
	case "show":
		if len(args) != 1 || !rePNo.MatchString(args[0]) {
			return usage("proposal show P-<n>")
		}
		return proposalsLegacy(db, args, w)
	case "resolve":
		return proposalResolve(db, args, w, stderr)
	case "", "-h", "--help", "help":
		fmt.Fprint(w, proposalUsage)
		if sub == "" {
			return &exit{exitUsage, ""}
		}
		return nil
	}
	return usage("proposal: 不明なサブコマンド %s(add / list / show / resolve)", sub)
}

func proposalAdd(db *store.DB, args []string, w, stderr io.Writer) error {
	var in appproposal.AddReq
	var tfile string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--role", "--title", "--text", "--text-file":
			if i+1 >= len(args) {
				return usage("%s に値が必要です", a)
			}
			i++
			switch a {
			case "--role":
				in.Role = args[i]
			case "--title":
				in.Title = args[i]
			case "--text":
				in.Text = args[i]
			default:
				tfile = args[i]
			}
		case "--from", "--name", "--pane":
			return usage("proposal: 提案者は herdr から自動で決まります")
		default:
			return usage("proposal: 不明な引数 %s", a)
		}
	}
	if !reRole.MatchString(in.Role) {
		return usage("proposal: --role は roles/ のファイル名(全体に関わるなら -)")
	}
	if blank(in.Title) {
		return usage("proposal: --title が必要です")
	}
	if tfile != "" {
		b, err := readHead(tfile, 20000)
		if err != nil {
			return die("--text-file を読めません: %s", tfile)
		}
		in.Text = b
	}
	if blank(in.Text) {
		return usage("proposal: --text か --text-file が必要です")
	}
	l, err := label(db, stderr)
	if err != nil {
		return err
	}
	var r appproposal.AddResult
	if err := callAppW(db, app.Agent(l.Name), stderr, "proposal.add", in, &r); err != nil {
		return err
	}
	st := "saved-undelivered"
	if r.Delivered {
		st = "delivered"
	}
	fmt.Fprintf(w, "%s %s\n", r.ID, st)
	return nil
}

// readHead は $(head -c n f): 先頭 n バイト(NUL は落ち、末尾の改行も落とす)。通常のファイルでなければ err。
func readHead(path string, n int) (string, error) {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", errors.New("not a file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(n)))
	if err != nil {
		return "", err
	}
	return strings.TrimRight(strings.ReplaceAll(string(b), "\x00", ""), "\n"), nil
}

// proposalsLegacy は cmd_proposals: P-<n> なら全文、--status <s> ならその状態の一覧、ほかは全部の一覧。
func proposalsLegacy(db *store.DB, args []string, w io.Writer) error {
	a1 := ""
	if len(args) > 0 {
		a1 = args[0]
	}
	var r appproposal.TextResult
	if rePNo.MatchString(a1) {
		if err := callAppW(db, app.Human(), io.Discard, "proposal.show", appproposal.GetReq{ID: a1}, &r); err != nil {
			return err
		}
		fmt.Fprint(w, r.Text)
		return nil
	}
	status := ""
	if a1 == "--status" {
		if len(args) > 1 {
			status = args[1]
		}
		if status == "" { // 操作は空を全部とみなすので、空の指定はここで断る
			return usage("proposals: --status は open|applied|rejected")
		}
	}
	if err := callAppW(db, app.Human(), io.Discard, "proposal.list", appproposal.ListReq{Status: status}, &r); err != nil {
		return err
	}
	fmt.Fprint(w, r.Text)
	return nil
}

func proposalResolve(db *store.DB, args []string, w, stderr io.Writer) error {
	if len(args) < 1 || !rePNo.MatchString(args[0]) {
		return usage("proposal-resolve P-<n> --status applied|rejected [--note N]")
	}
	f, err := flags("proposal-resolve", args[1:], []string{"--status", "--note"}, nil)
	if err != nil {
		return err
	}
	if st := f["--status"]; st != "applied" && st != "rejected" { // 報告者の確かめ(herdr)より先に
		return usage("proposal-resolve: --status は applied|rejected")
	}
	by := app.Human()
	if os.Getenv("HERDR_PANE_ID") != "" {
		l, err := label(db, stderr)
		if err != nil {
			return err
		}
		by = app.Agent(l.Name)
	}
	var r appproposal.ResolveResult
	if err := callAppW(db, by, stderr, "proposal.resolve", appproposal.ResolveReq{ID: args[0], Status: f["--status"], Note: f["--note"]}, &r); err != nil {
		return err
	}
	fmt.Fprintf(w, "%s %s\n", r.ID, r.Status)
	return nil
}
