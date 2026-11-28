package job

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/app/rowfmt"
	"github.com/imohiyoko/herdrorchestrator/internal/jobs"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/config"
	kenv "github.com/imohiyoko/herdrorchestrator/internal/kernel/env"
)

// ValidName はジョブ名として使えるか(英数字で始まり、英数字・_・- の 64 字以内。dispatch は予約名)。
func ValidName(name string) bool { return jobs.ValidName(name) }

// Key は設定の行の名前(sched-job:<名前> か sched-settings:<名前>)。
func Key(name string, settings bool) string { return jobs.Key(name, settings) }

// Entry は job.list の 1 行。Source は定義の出どころ(取り込んでいないファイルならその案内)、Settings は上書き設定の出どころ。
type Entry struct {
	Name     string `api:"name" json:"name"`
	Source   string `api:"source" json:"source"`
	Settings string `api:"settings" json:"settings"`
}

// ListResult は job.list の結果。
type ListResult struct {
	Session string  `api:"session" json:"session"`
	Jobs    []Entry `api:"jobs" json:"jobs"`
}

// ShowReq は job.show・job.history の入力。
type ShowReq struct {
	Name     string `api:"name,path"`
	Settings bool   `api:"settings,optional"`
}

// ShowResult は今の本文。Found が偽なら DB に無く、Hint は取り込みの案内(無ければ空)。
type ShowResult struct {
	Key    string `api:"key" json:"key"`
	Body   string `api:"body" json:"body"`
	Source string `api:"source" json:"source"`
	Found  bool   `api:"found" json:"found"`
	Hint   string `api:"hint,optional" json:"hint,omitempty"`
}

// TextResult は tb の出力そのまま。
type TextResult struct {
	Text string `api:"text" json:"text"`
}

// ImportReq は job.import の入力。Names が空なら jobs/ のファイル全部。
type ImportReq struct {
	Names  string `api:"names,optional"` // , 区切り
	DryRun bool   `api:"dry_run,optional"`
	Shared bool   `api:"shared,optional"`
}

// ImportResult は tb job import の出力(行ごと)。scheduler が読めない理由は Env.Warn に書く。
// Failed があれば途中で止まった(それまでの行は書いてある)。
type ImportResult struct {
	Lines  []string `api:"lines" json:"lines"`
	Failed string   `api:"failed,optional" json:"failed,omitempty"`
}

func readOps(env *app.Env) []app.Op {
	return []app.Op{
		app.Query(env, "job.list", app.Entry("cmd:job:list", "tb job list"),
			func(context.Context, struct{}) (ListResult, error) { return listJobs(env) },
			define.Doc("ジョブの一覧と、定義・上書き設定の出どころ(db:<セッション> / db:* / file:<パス> / none)"),
			define.Authz("cmd:job:list"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("GET /v1/jobs"),
		),
		app.Query(env, "job.show", app.Entry("cmd:job:show", "tb job show"),
			func(_ context.Context, in ShowReq) (ShowResult, error) { return showJob(env, in) },
			define.Doc("ジョブ定義か上書き設定の今の本文と出どころ"),
			define.Authz("cmd:job:show", define.Resource("job", "name")),
			define.Expose(define.Internal, define.REST),
			define.HTTP("GET /v1/jobs/{name}"),
		),
		app.Query(env, "job.history", app.Entry("cmd:job:history", "tb job history"),
			func(_ context.Context, in ShowReq) (TextResult, error) { return historyJob(env, in) },
			define.Doc("ジョブ定義か上書き設定の変更の履歴(tb job history と同じ TSV)"),
			define.Authz("cmd:job:history", define.Resource("job", "name")),
			define.Expose(define.Internal, define.REST),
			define.HTTP("GET /v1/jobs/{name}/history"),
		),
		app.Command(env, "job.import", app.Cmd("cmd:job:import", "tb job import"),
			func(_ context.Context, in ImportReq) (ImportResult, error) { return importJobs(env, in) },
			define.Doc("jobs/*.conf(と settings/*.settings)を DB に取り込み、ファイルを退かす(tb job import。人だけ)。途中で止まっても成功で返り、failed に理由が入る(それまでの行は取り込み済み)"),
			define.Authz("cmd:job:import"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("POST /v1/jobs/import"),
		),
	}
}

func listJobs(env *app.Env) (ListResult, error) {
	db, done, err := env.DB()
	if err != nil {
		return ListResult{}, ierr(err)
	}
	defer done()
	e := schedEnv(env)
	names, err := e.Names(db.DB, db.Session)
	if err != nil {
		return ListResult{}, ierr(err)
	}
	r := ListResult{Session: db.Session, Jobs: []Entry{}}
	for _, j := range names {
		_, js, _ := e.Lookup(db.DB, db.Session, j, false)
		_, ss, _ := e.Lookup(db.DB, db.Session, j, true)
		if js == "none" && jobs.IsRegular(e.JobFile(j)) {
			js = "未取り込み:" + e.JobFile(j) + "(tb job import " + j + ")"
		}
		r.Jobs = append(r.Jobs, Entry{Name: j, Source: js, Settings: ss})
	}
	return r, nil
}

func showJob(env *app.Env, in ShowReq) (ShowResult, error) {
	if !jobs.ValidName(in.Name) {
		return ShowResult{}, badName(in.Name)
	}
	db, done, err := env.DB()
	if err != nil {
		return ShowResult{}, ierr(err)
	}
	defer done()
	e := schedEnv(env)
	r := ShowResult{Key: jobs.Key(in.Name, in.Settings)}
	r.Body, r.Source, r.Found = e.Lookup(db.DB, db.Session, in.Name, in.Settings)
	if !r.Found && !in.Settings && jobs.IsRegular(e.JobFile(in.Name)) {
		r.Hint = "(jobs/" + in.Name + ".conf は tb job import " + in.Name + " で取り込む)"
	}
	return r, nil
}

func historyJob(env *app.Env, in ShowReq) (TextResult, error) {
	if !jobs.ValidName(in.Name) {
		return TextResult{}, badName(in.Name)
	}
	db, done, err := env.DB()
	if err != nil {
		return TextResult{}, ierr(err)
	}
	defer done()
	var b strings.Builder
	if err := jobs.History(db.DB, db.Session, jobs.Key(in.Name, in.Settings), func(cols []string, vals []any) error {
		return rowfmt.EmitRow(&b, false, cols, vals, "")
	}); err != nil {
		return TextResult{}, ierr(err)
	}
	return TextResult{Text: b.String()}, nil
}

// importJobs は tb job import。行ごとの出力を Lines に積み、途中で止まったら Failed に理由を入れる。
func importJobs(env *app.Env, in ImportReq) (ImportResult, error) {
	var want []string
	for _, j := range strings.Split(in.Names, ",") {
		if j = strings.TrimSpace(j); j != "" {
			want = append(want, j)
		}
	}
	for _, j := range want {
		if !jobs.ValidName(j) {
			return ImportResult{}, badName(j)
		}
	}
	db, done, err := env.DB()
	if err != nil {
		return ImportResult{}, ierr(err)
	}
	defer done()
	e := schedEnv(env)
	if len(want) == 0 {
		want = e.FileJobs()
	}
	r := ImportResult{Lines: []string{}}
	say := func(f string, a ...any) { r.Lines = append(r.Lines, fmt.Sprintf(f, a...)) }
	fail := func(f string, a ...any) (ImportResult, error) { r.Failed = fmt.Sprintf(f, a...); return r, nil }
	dest, n := "", 0
	for _, j := range want {
		if !jobs.NameChars(j) {
			say("%s: ジョブ名に使えない文字があるので飛ばします", j)
			continue
		}
		f, sf := e.JobFile(j), e.SettingsFile(j)
		if !jobs.IsRegular(f) || jobs.IsLink(f) {
			say("%s: jobs/%s.conf がありません(通常のファイルのみ)", j, j)
			continue
		}
		if ok, err := config.HasRow(db.DB, db.Session, "sched-job:"+j, in.Shared); err != nil {
			return fail("%s", err.Error())
		} else if ok {
			say("%s: DB に行が既にあるので飛ばします(jobs/%s.conf はそのまま)", j, j)
			continue
		}
		if jobs.IsLink(sf) {
			say("%s: settings/%s.settings がシンボリックリンクなので飛ばします", j, j)
			continue
		}
		conf, err := jobs.ReadBody(f)
		if err != nil {
			return fail("読めません: %s", f)
		}
		settings, sfExists := "", jobs.IsRegular(sf)
		if sfExists {
			if settings, err = jobs.ReadBody(sf); err != nil {
				return fail("読めません: %s", sf) // 読めない上書き設定(ENABLED=0 など)を落として取り込まない
			}
		}
		ok, last, err := e.Check(j, conf, settings)
		if err != nil {
			return fail("一時ディレクトリを作れません")
		}
		if !ok {
			fmt.Fprintf(env.Warner(), "tb: scheduler がこの本文を受け付けません: %s\n", last)
			say("%s: scheduler が読めない定義なので飛ばします", j)
			continue
		}
		n++
		if in.DryRun {
			also := ""
			if settings != "" {
				also = " と settings/" + j + ".settings"
			}
			say("%s: jobs/%s.conf%s を取り込みます", j, j, also)
			continue
		}
		if dest == "" {
			dest = filepath.Join(kenv.StateDir(), "sched-imported", time.Now().Format("20060102-150405"))
			if os.MkdirAll(filepath.Join(dest, "jobs"), 0o755) != nil || os.MkdirAll(filepath.Join(dest, "settings"), 0o755) != nil {
				return fail("退かす先を作れません: %s", dest)
			}
		}
		if err := config.DBPut(db.DB, db.Session, "sched-job:"+j, conf, "import", in.Shared, ""); err != nil {
			return fail("%s", err.Error())
		}
		if settings != "" || sfExists {
			if err := config.DBPut(db.DB, db.Session, "sched-settings:"+j, settings, "import", in.Shared, ""); err != nil {
				return fail("%s(sched-job:%s は取り込み済み)", err.Error(), j)
			}
		}
		if moveFile(f, filepath.Join(dest, "jobs")) != nil {
			return fail("%s を退かせません(DB には取り込み済み)", f)
		}
		if sfExists && moveFile(sf, filepath.Join(dest, "settings")) != nil {
			return fail("%s を退かせません(DB には取り込み済み)", sf)
		}
		say("%s: 取り込み、ファイルを %s/ へ退かしました", j, dest)
	}
	if in.DryRun {
		say("(dry-run: 何も書いていません)")
	}
	if n == 0 {
		say("取り込むジョブはありません")
	}
	return r, nil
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

// ReadBody はジョブの本文のファイルを読む(tb job edit が書き換えた一時ファイルにも使う)。
func ReadBody(path string) (string, error) { return jobs.ReadBody(path) }
