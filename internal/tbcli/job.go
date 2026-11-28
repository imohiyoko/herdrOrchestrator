package tbcli

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	appapproval "github.com/imohiyoko/herdrorchestrator/internal/app/approval"
	"github.com/imohiyoko/herdrorchestrator/internal/app/job"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

const jobUsage = `tb job list   ジョブの一覧と、定義・上書き設定の出どころ(db:<セッション> / db:* / file:<パス> / none)
tb job show <job> [--settings]   今の本文(出どころは標準エラーに 1 行)
tb job set <job> [--settings] [--shared] < 本文   書く(人だけ。scheduler が読めることを確かめてから)
tb job edit <job> [--settings] [--shared]   $VISUAL / $EDITOR で書き換える(人だけ)
tb job unset <job> [--settings] [--shared]   DB の行を消す(人だけ)
tb job import [--dry-run] [--shared] [<job> ...]   jobs/*.conf(と settings/*.settings)を DB に取り込み、ファイルを退かす(人だけ)
tb job history <job> [--settings]   変更の履歴
tb job rm <job> [--shared] [--keep-log]   ジョブを消す: 定義と上書き設定の DB の行(人だけ。どのセッションにも残らなければ logs/<job>.log も消す)
tb job run <job>   時刻に関係なく今すぐ 1 回動かす(既定は人だけ。ENABLED・GATE・SKIP_IF は効く。API は POST /v1/jobs/{name}/run)
(古い名前 tb sched-job も同じに使える。tb sched-job だけなら list)
`

// requireHuman はコマンドの中の人だけの確かめ(bash の require_human)。段階は権限段階の表(ADR 0006)と設定 approvals の cmd: の行で決まる。
func requireHuman(what string) error {
	return permErr(appapproval.RequireHuman(what, permDB))
}

// requirePolicyWrite は設定 policy を old から new に変える前の確かめ(変わる行ごとに policy:<操作> を見る)。
func requirePolicyWrite(old, new, what string) error {
	return permErr(appapproval.RequirePolicyWrite(old, new, what, permDB))
}

// permErr は perms の断りを tb の終了コード(1 か 20)にする。
func permErr(err error) error {
	var d *appapproval.Denied
	if errors.As(err, &d) {
		return &exit{d.Code, d.Msg}
	}
	return err
}

// permDB は権限段階が設定 approvals を読むときだけ開く DB。
func permDB() (*sql.DB, string, func(), error) {
	db, err := openDB()
	if err != nil {
		return nil, "", nil, err
	}
	return db.DB, db.Session, func() { db.Close() }, nil
}

// cmdJob は tb job <サブコマンド>。legacy(tb sched-job)ならサブコマンドが無いときは list。
func cmdJob(args []string, w, stderr io.Writer, legacy bool) error {
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	if sub == "" && legacy {
		sub = "list"
	}
	switch sub {
	case "list":
		return jobList(db, args, w)
	case "show":
		return jobShow(db, args, w, stderr)
	case "set", "edit", "unset":
		return jobChange(db, sub, args, w, stderr)
	case "import":
		return jobImport(db, args, w, stderr)
	case "history":
		return jobHistory(db, args, w)
	case "run":
		if !legacy {
			return jobRun(db, args, w, stderr)
		}
	case "rm":
		if !legacy { // 新しい動詞は新しい名前だけ(tb sched-job には足さない)
			return jobRm(db, args, w)
		}
	case "", "-h", "--help", "help":
		if !legacy {
			fmt.Fprint(w, jobUsage)
			if sub == "" {
				return &exit{exitUsage, ""}
			}
			return nil
		}
	}
	if legacy {
		return usage("sched-job [list | show <job> [--settings] | set <job> [--settings] [--shared] < 本文 | edit <job> [--settings] [--shared] | unset <job> [--settings] [--shared] | import [--dry-run] [--shared] [<job> ...] | history <job> [--settings]]")
	}
	return usage("job: 不明なサブコマンド %s(list / show / set / edit / unset / rm / import / history)", sub)
}

func validJob(j string) error {
	if !job.ValidName(j) {
		return usage("ジョブ名は英数字で始まり、英数字・_・- の 64 字以内(dispatch は予約名): %s", j)
	}
	return nil
}

type jobArgs struct {
	job              string
	settings, shared bool
}

func parseJobArgs(args []string) (jobArgs, error) {
	var a jobArgs
	for _, s := range args {
		switch {
		case s == "--settings":
			a.settings = true
		case s == "--shared":
			a.shared = true
		case strings.HasPrefix(s, "-"):
			return a, usage("sched-job: 不明な引数 %s", s)
		default:
			if a.job != "" {
				return a, usage("sched-job: ジョブは 1 つ")
			}
			a.job = s
		}
	}
	if a.job == "" {
		return a, usage("sched-job: ジョブ名が必要です")
	}
	return a, validJob(a.job)
}

func jobList(db *store.DB, args []string, w io.Writer) error {
	if len(args) != 0 {
		return usage("sched-job list")
	}
	var r job.ListResult
	if err := callAppW(db, app.Human(), io.Discard, "job.list", struct{}{}, &r); err != nil {
		return err
	}
	fmt.Fprintf(w, "セッション: %s\n", r.Session)
	for _, j := range r.Jobs {
		fmt.Fprintf(w, "%s\t%s\tsettings=%s\n", j.Name, j.Source, j.Settings)
	}
	return nil
}

func jobShow(db *store.DB, args []string, w, stderr io.Writer) error {
	a, err := parseJobArgs(args)
	if err != nil {
		return err
	}
	r, err := jobLookup(db, a)
	if err != nil {
		return err
	}
	if !r.Found {
		return die("%s は DB にありません%s", r.Key, r.Hint)
	}
	fmt.Fprintf(stderr, "# %s: %s\n", r.Key, r.Source)
	if r.Body != "" {
		fmt.Fprintln(w, r.Body)
	}
	return nil
}

// jobLookup は API の job.show(今の本文と出どころ)。
func jobLookup(db *store.DB, a jobArgs) (job.ShowResult, error) {
	var r job.ShowResult
	err := callAppW(db, app.Human(), io.Discard, "job.show", job.ShowReq{Name: a.job, Settings: a.settings}, &r)
	return r, err
}

// stdinIsTTY は [[ -t 0 ]]。
func stdinIsTTY() bool {
	st, err := os.Stdin.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// stdinData は読んだ標準入力(承認待ちに積むとき、読んだあとでも中身を残せるように)。
var stdinData *[]byte

func readStdin() (string, error) {
	b, err := io.ReadAll(os.Stdin)
	stdinData = &b
	return strings.TrimRight(string(b), "\n"), err
}

// editBody は $VISUAL / $EDITOR(既定 vi)で本文を書き換える。
func editBody(cur string, has bool) (string, error) {
	f, err := os.CreateTemp("", "tb-edit-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	if has {
		fmt.Fprintln(f, cur)
	}
	f.Close()
	ed := os.Getenv("VISUAL")
	if ed == "" {
		ed = os.Getenv("EDITOR")
	}
	if ed == "" {
		ed = "vi"
	}
	cmd := exec.Command(ed, f.Name())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", die("編集を中止しました")
	}
	b, err := job.ReadBody(f.Name())
	if err != nil {
		return "", die("編集した本文を読めません: %s", f.Name())
	}
	return b, nil
}

func jobChange(db *store.DB, sub string, args []string, w, stderr io.Writer) error {
	a, err := parseJobArgs(args)
	if err != nil {
		return err
	}
	if err := requireHuman("tb job " + sub); err != nil {
		return err
	}
	key := job.Key(a.job, a.settings)
	var r job.Result
	var body string
	switch sub {
	case "unset":
		if err := callApp(db, "tb job unset", "job.unset", job.UnsetReq{Name: a.job, Settings: a.settings, Shared: a.shared}, &r); err != nil {
			return err
		}
		if r.Pending != nil {
			return pendingExit(w, r.Pending)
		}
		fmt.Fprintf(w, "%s: %s\n", key, r.Source)
		return nil
	case "set":
		if stdinIsTTY() {
			return usage("sched-job set <job>: 本文は標準入力から渡す(例: tb job set %s < jobs/%s.conf)", a.job, a.job)
		}
		if body, err = readStdin(); err != nil {
			return err
		}
	case "edit":
		cur, err := jobLookup(db, a)
		if err != nil {
			return err
		}
		if body, err = editBody(cur.Body, cur.Found); err != nil {
			return err
		}
	}
	// scheduler が読めることを確かめてから書く(API の job.set)
	if err := callApp(db, "tb job "+sub, "job.set", job.SetReq{Name: a.job, Body: body, Settings: a.settings, Shared: a.shared, How: sub}, &r); err != nil {
		return err
	}
	if r.Pending != nil {
		return pendingExit(w, r.Pending)
	}
	if r.Rejected != "" {
		fmt.Fprintf(stderr, "tb: scheduler がこの本文を受け付けません: %s\n", r.Rejected)
		return die("%s は書きませんでした", key)
	}
	fmt.Fprintf(w, "%s: %s\n", key, r.Source)
	return nil
}

func jobImport(db *store.DB, args []string, w, stderr io.Writer) error {
	var in job.ImportReq
	var want []string
	for _, s := range args {
		switch {
		case s == "--dry-run":
			in.DryRun = true
		case s == "--shared":
			in.Shared = true
		case strings.HasPrefix(s, "-"):
			return usage("sched-job import [--dry-run] [--shared] [<job> ...]")
		default:
			if err := validJob(s); err != nil {
				return err
			}
			want = append(want, s)
		}
	}
	if err := requireHuman("tb job import"); err != nil {
		return err
	}
	in.Names = strings.Join(want, ",")
	var r job.ImportResult
	if err := callAppW(db, app.Human(), stderr, "job.import", in, &r); err != nil {
		return err
	}
	for _, l := range r.Lines {
		fmt.Fprintln(w, l)
	}
	if r.Failed != "" {
		return die("%s", r.Failed)
	}
	return nil
}

func jobHistory(db *store.DB, args []string, w io.Writer) error {
	a, err := parseJobArgs(args)
	if err != nil {
		return err
	}
	var r job.TextResult
	if err := callAppW(db, app.Human(), io.Discard, "job.history", job.ShowReq{Name: a.job, Settings: a.settings}, &r); err != nil {
		return err
	}
	fmt.Fprint(w, r.Text)
	return nil
}

// jobRm は tb job rm: ジョブの定義(sched-job:<job>)と上書き設定(sched-settings:<job>)の行を消す(API の job.rm)。
// どのセッションにも行が残らなければ、scheduler のログ(logs/<job>.log)も消す(--keep-log で残す)。履歴(config_changes)は残す。
func jobRm(db *store.DB, args []string, w io.Writer) error {
	keepLog := false
	var rest []string
	for _, s := range args {
		if s == "--keep-log" {
			keepLog = true
		} else {
			rest = append(rest, s)
		}
	}
	a, err := parseJobArgs(rest)
	if err != nil {
		return err
	}
	if a.settings {
		return usage("job rm: --settings は使えません(上書き設定だけ消すなら tb job unset %s --settings)", a.job)
	}
	if err := requireHuman("tb job rm"); err != nil {
		return err
	}
	which := "このセッション " + db.Session + " の行"
	if a.shared {
		which = "共通の行"
	}
	var r job.Result
	if err := callApp(db, "tb job rm", "job.rm", job.RmReq{Name: a.job, Shared: a.shared, Strict: true, RemoveLog: !keepLog}, &r); err != nil {
		return err
	}
	if r.Pending != nil {
		return pendingExit(w, r.Pending)
	}
	fmt.Fprintf(w, "%s: %s を消しました(%s)\n", a.job, strings.Join(r.Gone, " と "), which)
	if r.Found {
		hint := ""
		if strings.HasPrefix(r.Source, "db:") && !a.shared {
			hint = "(共通の行は tb job rm " + a.job + " --shared で消す)"
		}
		fmt.Fprintf(w, "%s: まだ %s の定義で動きます%s\n", a.job, r.Source, hint)
	} else if r.FileKept {
		fmt.Fprintf(w, "%s: jobs/%s.conf は残しています(SCHED_FILE_FALLBACK=1 のときだけ読まれる)\n", a.job, a.job)
	}
	if r.LogFailed != "" {
		return die("%s を消せません(DB の行は消しました)", r.LogFailed)
	}
	if r.LogRemoved != "" {
		fmt.Fprintf(w, "%s: ログ %s を消しました\n", a.job, r.LogRemoved)
	}
	return nil
}

// jobRun は tb job run <job>: API の job.run(時刻に関係なく今すぐ 1 回)。動かなかった回(skipped_* / failed)は 1。
func jobRun(db *store.DB, args []string, w, stderr io.Writer) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return usage("job run <job>")
	}
	who, err := requester()
	if err != nil {
		return err
	}
	var r job.RunResult
	if err := callAppW(db, app.PrincipalOf(who), stderr, "job.run", job.RunReq{Name: args[0]}, &r); err != nil {
		return err
	}
	line := r.Name + ": " + r.Action
	if r.Reason != "" {
		line += "(" + r.Reason + ")"
	} else if r.Exit != nil {
		line += fmt.Sprintf("(exit %d)", *r.Exit)
	}
	fmt.Fprintln(w, line)
	if r.Stdout != "" {
		fmt.Fprintln(w, r.Stdout)
	}
	if !r.OK {
		return &exit{1, ""}
	}
	return nil
}

// moveFile は mv f dir/(別のファイルシステムならコピーして消す)。
func moveFile(f, dir string) error {
	to := filepath.Join(dir, filepath.Base(f))
	if os.Rename(f, to) == nil {
		return nil
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return err
	}
	st, err := os.Stat(f)
	if err != nil {
		return err
	}
	if err := os.WriteFile(to, b, st.Mode().Perm()); err != nil {
		return err
	}
	return os.Remove(f)
}
