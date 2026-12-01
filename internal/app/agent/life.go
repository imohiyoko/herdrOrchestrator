package agent

// agent の起動の部品と、戻す(revive)・再起動(restart)の中身(tb の agents.sh の do_agent_revive / do_agent_restart)。
// 承認後の実行・recipe・tb agent-new などからも呼ぶ。警告は stderr に書く(tb は標準エラー、API の操作は結果の Warnings)。

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/imohiyoko/herdrorchestrator/internal/agents"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/config"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/memfree"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/transport"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/util"
	"github.com/imohiyoko/herdrorchestrator/internal/limits"
	"github.com/imohiyoko/herdrorchestrator/internal/teams"
	"github.com/imohiyoko/herdrorchestrator/internal/tickets"
)

// KindAll は KIND_ALL。
var KindAll = []string{"claude", "codex", "gemini"}

func nowTS() string { return time.Now().UTC().Format("2006-01-02T15:04:05Z") }

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func blank(s string) bool { return strings.TrimFunc(s, config.IsSpace) == "" }

// ---------- 戻す(revive) ----------

var ModelRE = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

const KindDefault = "claude"

func KindValid(k string) bool { return slices.Contains(KindAll, k) }

// KindRequire は kind_require: 対応していなければ理由(KIND_ERR)。
func KindRequire(kind, item, note string) (string, bool) {
	if !KindValid(kind) {
		return "kind=" + kind + " は未知の kind です(使えるのは: " + strings.Join(KindAll, " ") + ") item=kind", false
	}
	if KindSupports(kind, item) {
		return "", true
	}
	if note != "" {
		note = " (" + note + ")"
	}
	return "kind=" + kind + " は " + item + " に対応していません item=" + item + note + "。claude の引数を代わりに渡すことはしません(docs/agent-kinds.md)", false
}

// CheckLaunch は kind_check_launch: 要求された起動(モデル指定・会話の再開)に対応していなければ 12。
func CheckLaunch(kind, model, sess string) *Result {
	if m, ok := KindRequire(kind, "launch", ""); !ok {
		return &Result{Code: 12, Out: m}
	}
	if model != "" {
		if m, ok := KindRequire(kind, "model", "--model "+model); !ok {
			return &Result{Code: 12, Out: m}
		}
		if kind != "claude" || !ModelRE.MatchString(model) {
			return &Result{Code: 12, Out: "kind=" + kind + " のモデル名として使えません item=model: " + model}
		}
	}
	if sess != "" {
		if m, ok := KindRequire(kind, "resume", "session "+sess+" で再開できない。新しい会話にするなら --fresh"); !ok {
			return &Result{Code: 12, Out: m}
		}
	}
	return nil
}

// LaunchArgs は kind_launch_args: herdr agent start の -- 以降。
func LaunchArgs(kind, sess, model string) []string {
	var a []string
	if kind == "claude" {
		if sess != "" {
			a = append(a, "--resume", sess)
		}
		if model != "" {
			a = append(a, "--model", model)
		}
	}
	return a
}

// RoleModelFor は role_model_for: 設定 role-models で、名前(name:<glob>)か役割の glob に当たるモデル。
// reg が空でなければ台帳の role の代わりに使う(role_name_of の第 2 引数)。
// チームの model(設定 team:<名前>)は role-models より先に効く(agent の個別の --model > チーム > 全体。ADR 0004)。
func RoleModelFor(db *store.DB, name, reg string) string {
	r := agents.NewRoles(db.DB, db.Session)
	if t, ok := r.TeamOf(name); ok && t.Model != "" {
		return t.Model
	}
	body, _, ok := config.Lookup(db.DB, db.Session, "role-models")
	if !ok {
		return ""
	}
	var have []string
	if reg != "" {
		have = r.FilesForReg(name, reg)
	} else if s, _ := r.NameOf(name); s != "" {
		have = strings.Split(s, ",")
	}
	for _, line := range config.Lines(body) {
		line = config.Trim(config.StripComment(line))
		k, v, has := strings.Cut(line, "=")
		if !has {
			continue
		}
		k, v = config.Trim(k), config.Trim(v)
		if !ModelRE.MatchString(v) {
			continue
		}
		if p, ok := strings.CutPrefix(k, "name:"); ok {
			if util.Glob(p, name) {
				return v
			}
			continue
		}
		for _, x := range have {
			if util.Glob(k, x) {
				return v
			}
		}
	}
	return ""
}

// ModelWithRoleDefault は model_with_role_default: 明示が無ければ役割の既定モデル(kind がモデル指定に対応するときだけ)。
func ModelWithRoleDefault(db *store.DB, model, kind, name, role string) string {
	if model != "" {
		return model
	}
	if !KindSupports(kind, "model") {
		return ""
	}
	return RoleModelFor(db, name, role)
}

// KillKeep は Register / ReviveAt の kill に渡すと、止めてよいかの判定を付け直さずに残す(眠りから起こすとき)。
const KillKeep = "keep"

// Register は agent_register: 台帳に登録する(新しい命のたびに判定フラグは付け直し)。
// 起こしている途中(waking)の行は waking のまま(起こす側が起動と最初の指示のあとで running にする)。
// kill が KillKeep なら、止めてよいかの判定(killable とその理由・判定者・時刻・session)を今の行のまま残す(起こすのは同じ命の続き)。
//
// 登録は起動枠の確保を兼ねる(ADR 0010 の 3「ふつうの起動も起動の直前に同じ枠の確保を通す」): 起動する前に呼び、
// 動作中の数(running と waking。自分の行は除く)と空きメモリを、行を running にする書き込みと同じトランザクション
// (BEGIN IMMEDIATE。DB 全体で直列)で確かめる。足りなければ何も書かず *NoSlotError を返す。台帳にまだ行の無い起動
// (new・spawn)は、この INSERT がそのまま予約になる。すでに waking の行(ReserveWake で確保済み)は数え直さない。
func Register(db *store.DB, name, cwd, model, role, by, kill, why, kind string) error {
	ts := nowTS()
	keep := 0
	if kill == KillKeep {
		kill, why, keep = "unknown", "", 1
	}
	var kby, kat any
	if kill != "unknown" {
		kby, kat = by, ts
	}
	set := limits.Load(db.DB, db.Session)
	max, lim := set.Max("max_running_agents")
	ctx := context.Background()
	c, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err := c.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_, _ = c.ExecContext(ctx, "ROLLBACK")
		}
	}()
	var cur string
	if err := c.QueryRowContext(ctx, `SELECT state FROM main.agents WHERE herdr_session=? AND name=?`, db.Session, name).Scan(&cur); err != nil && err != sql.ErrNoRows {
		return err
	}
	if cur != "waking" {
		if w := MemoryShort(set); w != "" {
			return &NoSlotError{Why: w}
		}
		var n int
		if err := c.QueryRowContext(ctx, `SELECT COUNT(*) FROM main.agents WHERE herdr_session=? AND name<>? AND state IN (`+agents.Occupying+`)`, db.Session, name).Scan(&n); err != nil {
			return err
		}
		if limits.Exceeds(n+1, max, lim) {
			return &NoSlotError{Why: fmt.Sprintf("動作中の agent が上限です(動作中 %d、上限 max_running_agents=%d)", n, max)}
		}
	}
	if _, err := c.ExecContext(ctx, `INSERT INTO main.agents (name, kind, herdr_session, cwd, model, role, state, killable, killable_reason, killable_by, killable_at, created_by, created_at, updated_at)
    VALUES (?, ?, ?, NULLIF(?,''), NULLIF(?,''), NULLIF(?,''), 'running', ?, NULLIF(?,''), ?, ?, ?, ?, ?)
    ON CONFLICT(herdr_session, name) DO UPDATE SET state=CASE WHEN state='waking' THEN 'waking' ELSE 'running' END, stopped_at=NULL, pane_id=NULL, kind=excluded.kind,
      cwd=COALESCE(excluded.cwd, cwd), model=COALESCE(excluded.model, model), role=COALESCE(excluded.role, role),
      killable=CASE WHEN ? THEN killable ELSE excluded.killable END,
      killable_reason=CASE WHEN ? THEN killable_reason ELSE excluded.killable_reason END,
      killable_by=CASE WHEN ? THEN killable_by ELSE excluded.killable_by END,
      killable_at=CASE WHEN ? THEN killable_at ELSE excluded.killable_at END,
      killable_session=CASE WHEN ? THEN killable_session ELSE NULL END, updated_at=excluded.updated_at`,
		name, kind, db.Session, cwd, model, role, kill, why, kby, kat, by, ts, ts, keep, keep, keep, keep, keep); err != nil {
		return err
	}
	if _, err := c.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	done = true
	return nil
}

// NoSlotError は Register が起動枠を確保できなかったとき(動作中の上限か空きメモリ)。台帳は何も変えていない。
type NoSlotError struct{ Why string }

func (e *NoSlotError) Error() string { return e.Why }

// noSlot は Register の失敗が起動枠の不足なら、終了コード 4 の結果を返す。
func noSlot(err error, name string) (Result, bool) {
	var ns *NoSlotError
	if !errors.As(err, &ns) {
		return Result{}, false
	}
	return Result{Code: 4, Out: ns.Why + "。" + name + " を起動しません(台帳は変えていません)。止める候補は tb agent-shed、上限を変えるのは人(tb limits set max_running_agents <数>)"}, true
}

// FirstPrompt は first_prompt: 起動直後の agent に最初の指示を送る。送れない・確かめられないときは理由(FP_NOTE)。
func FirstPrompt(db *store.DB, name, prompt, by string, stderr io.Writer) string {
	if !transport.WaitReady(name) {
		fmt.Fprintf(stderr, "tb: %s が入力待ちにならないため最初の指示を送っていません\n", name)
		return "最初の指示は未送信(" + envOr("TB_SPAWN_READY_SEC", "60") + " 秒待っても入力待ちになりません。tb send で送り直す)"
	}
	sent := false
	for i := 0; i < 5; i++ {
		if transport.Send(db.DB, db.Session, name, "[from: tb / agent / "+by+"] "+util.Oneline(prompt, 4000), "agent:"+name, "agent", io.Discard) == transport.Sent {
			sent = true
			break
		}
		time.Sleep(time.Duration(SecEnv("TB_SPAWN_RETRY_SEC", 3) * float64(time.Second)))
	}
	if !sent {
		return "最初の指示は未送信(tb send などで送り直す)"
	}
	if !transport.VerifyPrompt(name) {
		fmt.Fprintf(stderr, "tb: %s に送ったが処理を確認できません。pane で Enter を押してください\n", name)
		return "最初の指示は送ったが処理が始まったか確認できません(二重になるので再送せず、" + name + " の pane で Enter を押してください)"
	}
	return ""
}

func SecEnv(k string, def float64) float64 {
	if f, err := strconv.ParseFloat(envOr(k, strconv.FormatFloat(def, 'f', -1, 64)), 64); err == nil {
		return f
	}
	return 0
}

// RefuseRunning は limits_refuse_running <add>: 動作中の agent が add 増えると上限を超えるなら理由を stderr に出して 4。
func RefuseRunning(db *store.DB, add int, stderr io.Writer) bool {
	if add > 0 {
		if why := MemoryShort(limits.Load(db.DB, db.Session)); why != "" {
			fmt.Fprintf(stderr, "tb: %s。何も作りません。 止める候補は tb agent-shed、しきい値を変えるのは人(tb limits set min_free_memory_pct <数>)\n", why)
			return true
		}
	}
	running, _, ok := Counts(db)
	if !ok {
		return false
	}
	max, lim := limits.Load(db.DB, db.Session).Max("max_running_agents")
	if limits.Exceeds(running+add, max, lim) {
		fmt.Fprintf(stderr, "tb: 動作中の agent が上限です(動作中 %d、上限 max_running_agents=%d)。何も作りません。 止める候補は tb agent-shed、上限を変えるのは人(tb limits set max_running_agents <数>)\n", running, max)
		return true
	}
	return false
}

// TeamRunningWhy は、チーム team の max_running_agents(設定 team:<名前> の limits)を、動作中のメンバーが add 増えると超えるなら理由。
// チームが空・上書きが無ければ空(全体の max_running_agents は RefuseRunning が見る)。数えるのは台帳で動作中のメンバーだけ。
func TeamRunningWhy(db *store.DB, team string, add int) string {
	if team == "" {
		return ""
	}
	t, ok := teams.Load(db.DB, db.Session, team)
	if !ok {
		return ""
	}
	v, ok := t.Limit("max_running_agents")
	if !ok {
		return ""
	}
	max, lim := limits.Cap(v)
	if !lim {
		return ""
	}
	n := TeamCount(db, team, `state IN (`+agents.Occupying+`)`)
	if limits.Exceeds(n+add, max, lim) {
		return fmt.Sprintf("チーム %s の動作中の agent が上限です(動作中 %d、チームの max_running_agents=%d)。何も作りません。止める候補は tb agent-shed、上限を変えるのは人(tb team set %s)", team, n, max, team)
	}
	return ""
}

// TeamCount は台帳の agent のうち、cond に当たりチーム team に入る者の数。
func TeamCount(db *store.DB, team, cond string) int {
	rows, err := db.Query(`SELECT name, COALESCE(team,'') FROM agents WHERE ` + cond)
	if err != nil {
		return 0
	}
	var names [][2]string
	for rows.Next() {
		var n, t string
		if rows.Scan(&n, &t) == nil {
			names = append(names, [2]string{n, t})
		}
	}
	rows.Close()
	r := agents.NewRoles(db.DB, db.Session)
	all := teams.All(db.DB, db.Session) // チームの設定は 1 回だけ読む
	c := 0
	for _, n := range names {
		if t, _ := teams.OfAmong(all, n[1], n[0], r.Match); t == team {
			c++
		}
	}
	return c
}

// NewTeam は作る agent のチーム: 指定(--team)> members に当たる最初のチーム(役割は要求された role で比べる)。
func NewTeam(db *store.DB, name, team, role string) string {
	if team != "" {
		return team
	}
	r := agents.NewRoles(db.DB, db.Session)
	r.Hint(name, role)
	t, _ := teams.Of(db.DB, db.Session, name, r.Match)
	return t
}

// MemoryShort は min_free_memory_pct を空きメモリ率が下回っていれば、その理由を返す(足りていれば空)。
// 0(既定)は見ない。空き率を読めないときも空を返す(止めすぎるより通す)。
func MemoryShort(set limits.Set) string {
	min, err := strconv.Atoi(set.Get("min_free_memory_pct"))
	if err != nil || min <= 0 {
		return ""
	}
	free, ok := memfree.Percent()
	if !ok || free >= min {
		return ""
	}
	return fmt.Sprintf("空きメモリが少ないので agent を増やしません(空き %d%%、下限 min_free_memory_pct=%d)", free, min)
}

// DefaultCwd は AGENT_CWD(TB_AGENT_CWD、既定は TB_ROOT/..)。
func DefaultCwd() string {
	if d := os.Getenv("TB_AGENT_CWD"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("TB_ROOT"), "..")
}

func IsDir(d string) bool {
	st, err := os.Stat(d)
	return err == nil && st.IsDir()
}

// RegRow は台帳の行のうち起動に使う項目(Ok は行があるか)。
type RegRow struct {
	Ok                     bool
	Cwd, Model, Sess, Kind string
}

func RegRowOf(db *store.DB, name string) RegRow {
	var r RegRow
	var cwd, model, sess, kind sql.NullString
	if db.QueryRow(`SELECT cwd, model, session_id, kind FROM agents WHERE name=?`, name).Scan(&cwd, &model, &sess, &kind) == nil {
		r = RegRow{true, cwd.String, model.String, sess.String, kind.String}
		if r.Kind == "" {
			r.Kind = KindDefault
		}
	}
	return r
}

// Revive は do_agent_revive。
func Revive(db *store.DB, name string, fresh bool, model, prompt, by string, stderr io.Writer) Result {
	return ReviveContext(context.Background(), db, name, fresh, model, prompt, by, stderr)
}

// ReviveContext は Revive に ctx を足したもの。ctx の期限を過ぎたら、起動する前に時間切れ(11)にする。
func ReviveContext(ctx context.Context, db *store.DB, name string, fresh bool, model, prompt, by string, stderr io.Writer) Result {
	return ReviveAt(ctx, db, name, fresh, model, prompt, by, transport.Place{}, "unknown", stderr)
}

// ReviveAt は ReviveContext の置き場所と、止めてよいかの判定(kill。新しい命のたびに付け直す。既定 unknown)を選べるもの
// (agent セットが自分の workspace に戻す)。
func ReviveAt(ctx context.Context, db *store.DB, name string, fresh bool, model, prompt, by string, at transport.Place, kill string, stderr io.Writer) Result {
	live, err := agents.SyncLiveContext(ctx, db.DB, db.Session)
	if err != nil {
		return Result{Code: 11, Out: "herdr agent list に失敗しました"}
	}
	if _, ok := agents.LiveOf(live, name); ok {
		return Result{Code: 1, Out: name + " はすでに動いています"}
	}
	row := RegRowOf(db, name)
	if !row.Ok {
		if msg, other := agents.OtherSession(db.DB, db.Session, name); other {
			return Result{Code: 1, Out: msg}
		}
		return Result{Code: 1, Out: name + " は台帳にありません(新しく作るなら tb agent-new)"}
	}
	cwd := row.Cwd
	if model == "" {
		model = row.Model
	}
	lmodel := model // 台帳に書くのは明示か台帳の値だけ(役割の既定は書かない)
	sess := ""
	if !fresh {
		sess = row.Sess
	}
	model = ModelWithRoleDefault(db, model, row.Kind, name, "")
	if r := CheckLaunch(row.Kind, model, sess); r != nil {
		return *r
	}
	if cwd == "" || !IsDir(cwd) {
		if sess != "" {
			c := cwd
			if c == "" {
				c = "未記録"
			}
			return Result{Code: 1, Out: name + " の作業ディレクトリがありません(" + c + ")。--fresh なら " + DefaultCwd() + " で新しい会話として起動します"}
		}
		cwd = PhysDir(DefaultCwd())
	}
	why := ""
	if kill != "unknown" && kill != KillKeep {
		why = "復活時に指定"
	}
	if err := Register(db, name, cwd, lmodel, "", by, kill, why, row.Kind); err != nil {
		if r, ok := noSlot(err, name); ok {
			return r
		}
		return Result{Code: 1, Out: err.Error()}
	}
	if ctx.Err() != nil {
		_, _ = db.Exec(`UPDATE main.agents SET state='stopped', stopped_at=? WHERE herdr_session=? AND name=?`, nowTS(), db.Session, name)
		return Result{Code: 11, Out: name + " を起動する前に時間切れになりました(起動していません)"}
	}
	sp, ok := transport.SpawnAt(db.Path, row.Kind, name, cwd, LaunchArgs(row.Kind, sess, model), at)
	if !ok {
		if sp.Kept {
			_, _ = db.Exec(`UPDATE main.agents SET pane_id=? WHERE herdr_session=? AND name=?`, sp.Pane, db.Session, name)
			out := name + ": " + sp.Err
			if prompt != "" {
				out += "。最初の指示は未送信(答えたあと tb send などで送る)"
			}
			return Result{Code: 11, Out: out}
		}
		_, _ = db.Exec(`UPDATE main.agents SET state='stopped', stopped_at=? WHERE herdr_session=? AND name=?`, nowTS(), db.Session, name)
		return Result{Code: 11, Out: name + " を起動できません: " + sp.Err}
	}
	_, _ = db.Exec(`UPDATE main.agents SET pane_id=? WHERE herdr_session=? AND name=?`, sp.Pane, db.Session, name)
	how := "新しい会話"
	if sess != "" {
		how = "resume " + sess
	}
	out := name + " revived (" + how + ", pane " + sp.Pane + ", cwd " + cwd + ")"
	note := ""
	if prompt != "" {
		if note = FirstPrompt(db, name, prompt, by, stderr); note != "" {
			out += " / " + note
		}
	}
	return Result{Code: 0, Out: out, Note: note, Pane: sp.Pane, WS: sp.WS}
}

// PhysDir は $(cd D && pwd): 絶対パス(シンボリックリンクは解かない。bash の pwd と同じ論理パス)。
func PhysDir(d string) string {
	if filepath.IsAbs(d) {
		return filepath.Clean(d)
	}
	wd := os.Getenv("PWD")
	if wd == "" {
		wd, _ = os.Getwd()
	}
	return filepath.Join(wd, d)
}

// ---------- 再起動(restart) ----------

const RestartDefaultPrompt = "MCP の接続を張り直すために再起動しました。直前の作業を続けてください。まず MCP のツールが使えることを確認し、まだ使えないなら tb comment で報告してください。"

// Restart は do_agent_restart: 停止 + 同じ会話での復活。安全条件を全部満たすときだけ。
// 0 / 1 / 4 / 10(再開したが最初の指示を確認できない) / 11 / 12
func Restart(db *store.DB, st tickets.StatusSet, name, prompt, by string, stderr io.Writer) Result {
	return RestartContext(context.Background(), db, st, name, prompt, by, stderr)
}

// RestartContext は Restart に ctx を足したもの。ctx の期限を過ぎていたら、pane を閉じる前に時間切れ(11)にする。
func RestartContext(ctx context.Context, db *store.DB, st tickets.StatusSet, name, prompt, by string, stderr io.Writer) Result {
	t0 := time.Now()
	live, err := agents.SyncLiveContext(ctx, db.DB, db.Session)
	if err != nil {
		return Result{Code: 11, Out: "herdr agent list に失敗しました"}
	}
	a, ok := agents.LiveOf(live, name)
	if !ok {
		if msg, other := agents.OtherSession(db.DB, db.Session, name); other {
			return Result{Code: 1, Out: msg}
		}
		return Result{Code: 1, Out: name + " は動いていません(再起動は動いている agent だけ。止まっているなら tb agent-revive " + name + ")"}
	}
	if by == name {
		return Result{Code: 1, Out: "自分自身は再起動できません"}
	}
	pane, oldSess := a.PaneID, a.AgentSession.Value
	status, _ := a.AgentStatus.(string)
	if pane == "" {
		return Result{Code: 1, Out: name + " の pane が分かりません"}
	}
	if status != "idle" && status != "done" {
		s := status
		if s == "" {
			s = "状態不明"
		}
		return Result{Code: 1, Out: name + " は " + s + " のため再起動しません(idle か done のときだけ)"}
	}
	var open string
	_ = db.QueryRow(`SELECT COALESCE(group_concat(id, ' '),'') FROM tasks WHERE owner_agent=? AND status IN (`+st.SQLList("active")+`)`, name).Scan(&open)
	if open != "" && blank(prompt) {
		return Result{Code: 1, Out: name + " は " + st.Main("active") + " のタスク(" + open + ")を持っています。再開メモを --prompt で渡したときだけ再起動できます"}
	}
	row := RegRowOf(db, name)
	if oldSess == "" {
		oldSess = row.Sess
	}
	kind := row.Kind // 台帳に無ければ空(bash と同じく未知の kind として止める)
	// 閉じてから再開できないと困るので、再開できることを先に確かめる(だめなら何も止めない)
	if m, ok := KindRequire(kind, "resume", "同じ会話に戻れないので止めません"); !ok {
		return Result{Code: 12, Out: m}
	}
	if oldSess == "" {
		return Result{Code: 1, Out: name + " の session id が台帳にありません。同じ会話に戻れないので止めません"}
	}
	if row.Cwd == "" || !IsDir(row.Cwd) {
		c := row.Cwd
		if c == "" {
			c = "未記録"
		}
		return Result{Code: 1, Out: name + " の作業ディレクトリがありません(" + c + ")。同じ会話に戻れないので止めません"}
	}
	if blank(prompt) {
		prompt = RestartDefaultPrompt
	}
	if ctx.Err() != nil {
		return Result{Code: 11, Out: name + " を再起動する前に時間切れになりました(何も変えていません)"}
	}
	if !agents.ClosePaneContext(ctx, db.DB, db.Session, name, pane, oldSess) {
		return Result{Code: 11, Out: "pane " + pane + " を閉じられません"}
	}
	_, _ = agents.SyncLive(db.DB, db.Session)
	if RefuseRunning(db, 1, io.Discard) {
		return Result{Code: 4, Out: name + " を停止しましたが、動作中の agent が上限のため復活していません。停止のままです。上限が空いたら: tb agent-revive " + name + " [--fresh]"}
	}
	rev := Revive(db, name, false, "", prompt, by, stderr) // 閉じたあとは期限を過ぎても戻す(止めたままにしない)
	if rev.Code != 0 {
		return Result{Code: rev.Code, Out: name + " を停止しました(pane " + pane + " を閉じた)が、復活に失敗: " + rev.Out + "。停止のままです。自分で戻すなら: tb agent-revive " + name + " [--fresh](--fresh は新しい会話になります)"}
	}
	live, _ = agents.SyncLive(db.DB, db.Session)
	cur, _ := agents.LiveOf(live, name)
	how := ""
	switch ns := cur.AgentSession.Value; {
	case ns == "":
		how = "session unconfirmed (herdr reports none yet; was " + oldSess + ")"
	case ns == oldSess:
		how = "同じ会話に戻った(session " + oldSess + " のまま)"
	default:
		how = "session CHANGED (" + oldSess + " -> " + ns + "; verify it is the same conversation)"
	}
	out := fmt.Sprintf("%s restarted by %s: stop ok(pane %s を閉じた) / revive ok(%s) / %s / %d 秒", name, by, pane, strings.TrimPrefix(rev.Out, name+" revived "), how, int(time.Since(t0).Seconds()))
	if rev.Note != "" {
		return Result{Code: 10, Out: out + " / " + rev.Note}
	}
	return Result{Code: 0, Out: out}
}

// 同期に失敗したら ok=false(台帳の値で数える)。台帳を数えられなくても ok=false。
func Counts(db *store.DB) (running, working int, ok bool) {
	live, err := agents.SyncLive(db.DB, db.Session)
	if e := db.QueryRow(`SELECT COUNT(*) FROM agents WHERE state IN (` + agents.Occupying + `)`).Scan(&running); e != nil { // 起こしている途中も数える
		return 0, 0, false
	}
	for _, a := range live {
		if s, _ := a.AgentStatus.(string); s == "working" && agents.NameRE.MatchString(a.Name) {
			working++
		}
	}
	return running, working, err == nil
}

// KindSupports は kind_supports <kind> <項目>。
func KindSupports(kind, item string) bool {
	switch {
	case kind == "claude":
		return true
	case (kind == "codex" || kind == "gemini") && item == "launch":
		return true
	}
	return false
}

// RunningAt は台帳で pane に居る動作中の agent の名前(カンマ区切り。居なければ空)。
func RunningAt(db *store.DB, pane string) string {
	var reg string
	_ = db.QueryRow(`SELECT COALESCE(group_concat(name, ','),'') FROM agents WHERE herdr_session=? AND pane_id=? AND state='running'`, db.Session, pane).Scan(&reg)
	return reg
}
