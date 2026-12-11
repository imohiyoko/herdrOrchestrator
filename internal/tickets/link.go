package tickets

// チケットのリンク(tb link / unlink)とスプリント(tb sprint-add / sprint-start / sprint-close)の中身。

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/config"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

// LinkTypes はリンクの種類。
var LinkTypes = []string{"blocks", "relates", "duplicates"}

var (
	reID      = regexp.MustCompile(`^T-[A-Za-z0-9_]+-[0-9]{3,}$`)
	reSprint  = regexp.MustCompile(`^S-[A-Za-z0-9_]+-[A-Za-z0-9_-]+$`) // S-<project>-<期間>(例 S-ledger-2026W50)
	reProject = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	reFlow    = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`) // 流れ(例 review・gamma-delta)
	reSlugOut = regexp.MustCompile(`[^A-Za-z0-9_-]+`)
)

// NeedID は tb の need_id(文言も同じ)。
func NeedID(id string) error {
	if !reID.MatchString(id) {
		return invalid("タスク ID は T-<project>-NNN 形式: %s", id)
	}
	return nil
}

// NeedSprint は need_sprint。
func NeedSprint(id string) error {
	if !reSprint.MatchString(id) {
		return invalid("スプリント ID は S-<project>-<期間> 形式(例 S-ledger-2026W50): %s", id)
	}
	return nil
}

// NeedProject は need_project。
func NeedProject(p string) error {
	if !reProject.MatchString(p) {
		return invalid("project は英数字と _ のみ: %s", p)
	}
	return nil
}

func requireTask(db *store.DB, id string) error {
	ok, err := Exists(db.DB, id)
	if err != nil {
		return err
	}
	if !ok {
		return notFound(id)
	}
	return nil
}

// LinkCheck は link_args の検査(name は文言に入るコマンド名)。
func LinkCheck(db *store.DB, name, from, typ, to string) error {
	if err := NeedID(from); err != nil {
		return err
	}
	if err := NeedID(to); err != nil {
		return err
	}
	if !slices.Contains(LinkTypes, typ) {
		return invalid("リンクの種類は %s のどれか: %s", strings.Join(LinkTypes, " "), typ)
	}
	if from == to {
		return invalid("自分自身とはリンクできません: %s", from)
	}
	if err := requireTask(db, from); err != nil {
		return err
	}
	return requireTask(db, to)
}

// Link はリンクを足す(by は作った者)。足したら true、既にあれば false。
// blocks は、to から blocks をたどって from に着くなら循環なので断る。検査と挿入は 1 つの書き込みトランザクションで行う。
func Link(db *store.DB, from, typ, to, by, now string) (bool, error) {
	if err := LinkCheck(db, "link", from, typ, to); err != nil {
		return false, err
	}
	ctx := context.Background()
	db.RaceHook()
	var n int64
	if err := store.WriteTx(ctx, db.DB, func(conn *sql.Conn) error {
		if typ == "blocks" {
			var cyc int
			err := conn.QueryRowContext(ctx, `SELECT EXISTS (WITH RECURSIVE r(id) AS (SELECT ?1 UNION SELECT l.to_id FROM task_links l JOIN r ON l.from_id=r.id WHERE l.link_type='blocks')
			SELECT 1 FROM r WHERE id=?2)`, to, from).Scan(&cyc)
			if err != nil {
				return err
			}
			if cyc != 0 {
				return invalid("blocks が循環します: %s → %s", from, to)
			}
		}
		r, err := conn.ExecContext(ctx, `INSERT OR IGNORE INTO main.task_links (from_id, link_type, to_id, created_by, created_at, herdr_session)
		VALUES (?, ?, ?, ?, ?, ?)`, from, typ, to, by, now, db.Session)
		if err != nil {
			return err
		}
		n, _ = r.RowsAffected()
		return nil
	}); err != nil {
		return false, err
	}
	return n == 1, nil
}

// Unlink はリンクを外す(無ければ断る)。
func Unlink(db *store.DB, from, typ, to string) error {
	if err := LinkCheck(db, "unlink", from, typ, to); err != nil {
		return err
	}
	r, err := db.Exec(`DELETE FROM main.task_links WHERE herdr_session=? AND from_id=? AND link_type=? AND to_id=?`, db.Session, from, typ, to)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return refuse("そのリンクはありません: %s %s %s", from, typ, to)
	}
	return nil
}

// SprintSpec は新しいスプリント(開始・終了は YYYY-MM-DD か空。形は呼ぶ側が確かめる)。
type SprintSpec struct {
	Project, Name, Start, End, Goal string
	Flow                            string // 流れ(空なら other)。指定すると ID は <project>-<流れ>-<期間>
}

// FlowOther は振り分けが決まらないときの流れ。新しい流れは sprint-add --flow で作ってよい。
const FlowOther = "other"

// NeedFlow は流れの名前の形を確かめる(小文字の英数字と -)。
func NeedFlow(f string) error {
	if !reFlow.MatchString(f) {
		return invalid("流れは小文字の英数字と - だけ(例 review・gamma-delta): %s", f)
	}
	return nil
}

// FlowRule は振り分けの 1 行。Kind は "label"(ラベルが完全一致)か "title"(題に語が含まれる。大文字小文字は区別しない)。
type FlowRule struct{ Kind, Match, Flow string }

// ParseFlowRules は flows.conf の本文を読む。行は `label <ラベル> <流れ>` か `title <語> <流れ>`(空白区切り)。
// # から始まる行と空行は読み飛ばす。形の合わない行・流れの名前が不正な行も読み飛ばす。ファイルの順に先に合った行が勝つ。
func ParseFlowRules(body string) []FlowRule {
	var rs []FlowRule
	for _, ln := range strings.Split(body, "\n") {
		f := strings.Fields(ln)
		if len(f) != 3 || strings.HasPrefix(f[0], "#") || (f[0] != "label" && f[0] != "title") || NeedFlow(f[2]) != nil {
			continue
		}
		rs = append(rs, FlowRule{Kind: f[0], Match: f[1], Flow: f[2]})
	}
	return rs
}

// LoadFlowRules は TB_CONFIG_DIR/flows.conf を読む。無ければ空(全部 other)。
func LoadFlowRules() []FlowRule {
	d := os.Getenv("TB_CONFIG_DIR")
	if d == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(d, "flows.conf"))
	if err != nil {
		return nil
	}
	return ParseFlowRules(string(b))
}

// FlowFor は tb add の振り分け: 規則の順に labels と title を見て、最初に合った流れを返す。決まらなければ other。
func FlowFor(rules []FlowRule, labels []string, title string) string {
	lt := strings.ToLower(title)
	for _, r := range rules {
		switch r.Kind {
		case "label":
			if slices.Contains(labels, r.Match) {
				return r.Flow
			}
		case "title":
			if strings.Contains(lt, strings.ToLower(r.Match)) {
				return r.Flow
			}
		}
	}
	return FlowOther
}

// SprintCode はスプリントの ID(S- を除いた <project>-<流れ>-<期間>。流れを省くと <project>-<期間>)を決める。
//   - 開始日があり、終わりが無いか同じ ISO 週の中: <project>-<流れ>-<ISO 年>W<週>(例 web-review-2026W50)
//   - 開始日があり、それより長い: <project>-<流れ>-<開始日 YYYYMMDD>-<日数>d(例 web-review-20261207-14d)
//   - 開始日が無い: <project>-<流れ>-<名前の英数字・_ ・- だけ残したもの>
func SprintCode(sp SprintSpec) (string, error) {
	if sp.Flow != "" {
		sp.Project = sp.Project + "-" + sp.Flow // 流れを指定したら <project>-<流れ>(別 project の同じ流れ・期間と ID が衝突しない)
	}
	if sp.Start != "" {
		t, err := time.Parse("2006-01-02", sp.Start)
		if err != nil {
			return "", invalid("sprint-add: --start は YYYY-MM-DD の日付: %s", sp.Start)
		}
		if sp.End == "" {
			y, w := t.ISOWeek()
			return fmt.Sprintf("%s-%dW%02d", sp.Project, y, w), nil
		}
		e, err := time.Parse("2006-01-02", sp.End)
		if err != nil {
			return "", invalid("sprint-add: --end は YYYY-MM-DD の日付: %s", sp.End)
		}
		y, w := t.ISOWeek()
		if ey, ew := e.ISOWeek(); ey == y && ew == w {
			return fmt.Sprintf("%s-%dW%02d", sp.Project, y, w), nil
		}
		days := int((e.Unix()-t.Unix())/86400) + 1 // Duration は約 292 年で飽和するので秒の差で数える
		return fmt.Sprintf("%s-%s-%dd", sp.Project, t.Format("20060102"), days), nil
	}
	slug := strings.Trim(reSlugOut.ReplaceAllString(strings.TrimSpace(sp.Name), "-"), "-_")
	if slug == "" {
		return "", invalid("sprint-add: 名前から ID を作れません(英数字を含む名前か --start が要ります): %s", sp.Name)
	}
	return sp.Project + "-" + slug, nil
}

// SprintAdd はスプリントを作る(planned)。ID(S-<project>-<期間>)を返す。同じ ID があれば断る。
func SprintAdd(db *store.DB, sp SprintSpec, now string) (string, error) {
	if sp.Project == "" {
		return "", invalid("sprint-add: -p <project> が必要です")
	}
	if err := NeedProject(sp.Project); err != nil {
		return "", err
	}
	if strings.TrimFunc(sp.Name, config.IsSpace) == "" {
		return "", invalid("sprint-add: -n <名前> が必要です")
	}
	if sp.Start != "" && sp.End != "" && sp.End < sp.Start {
		return "", invalid("sprint-add: --end は --start より後にする")
	}
	if sp.Flow != "" {
		if err := NeedFlow(sp.Flow); err != nil {
			return "", err
		}
	}
	code, err := SprintCode(sp) // 流れを指定したら ID は <project>-<流れ>、流れを省くと <project>(従来どおり)
	if err != nil {
		return "", err
	}
	if sp.Flow == "" {
		sp.Flow = FlowOther
	}
	// 同じ ID の同時作成は PRIMARY KEY が断る(下の INSERT が失敗する)。先に見るのは文面のため。
	// 既にある ID が別の流れのもの(例: 流れなしの名前 review-2026W50 と、流れ review の 2026W50)なら、
	// 既にある方はそのままにして、新しい方に -2, -3 ... を付けて分ける。同じ流れなら同じスプリントなので断る
	base := code
	for n := 2; ; n++ {
		var have string
		err := db.QueryRow(`SELECT flow FROM sprints WHERE id=?`, code).Scan(&have)
		if err == sql.ErrNoRows {
			break
		}
		if err != nil {
			return "", err
		}
		if have == sp.Flow {
			return "", refuse("同じスプリントが既にあります: S-%s(期間か名前を変える)", code)
		}
		code = fmt.Sprintf("%s-%d", base, n)
	}
	if _, err := db.Exec(`INSERT INTO main.sprints (id, project, name, goal, start_date, end_date, created_at, herdr_session, flow)
		VALUES (?, ?, ?, NULLIF(?,''), NULLIF(?,''), NULLIF(?,''), ?, ?, ?)`, code, sp.Project, sp.Name, sp.Goal, sp.Start, sp.End, now, db.Session, sp.Flow); err != nil {
		return "", refuse("スプリントを作れませんでした(S-%s): %v", code, err)
	}
	return "S-" + code, nil
}

// SprintRow は sprint_row: スプリントの state と project。
func SprintRow(db *sql.DB, id string) (state, project string, err error) {
	state, project, _, err = sprintRowFlow(db, id)
	return
}

func sprintRowFlow(db *sql.DB, id string) (state, project, flow string, err error) {
	if err := NeedSprint(id); err != nil {
		return "", "", "", err
	}
	err = db.QueryRow(`SELECT state, project, flow FROM sprints WHERE id=?`, strings.TrimPrefix(id, "S-")).Scan(&state, &project, &flow)
	if err == sql.ErrNoRows {
		return "", "", "", refuse("スプリントが見つかりません: %s", id)
	}
	return state, project, flow, err
}

// ActiveSprint は project の流れ flow で active なスプリントの番号(S- なし)。無ければ空。
func ActiveSprint(db *sql.DB, project, flow string) (string, error) {
	var sid string
	err := db.QueryRow(`SELECT id FROM sprints WHERE project=? AND flow=? AND state='active' LIMIT 1`, project, flow).Scan(&sid)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return sid, err
}

// SprintStart は planned → active(同じ project・同じ流れの active は 1 つだけ)。
func SprintStart(db *store.DB, id, now string) error {
	st, project, flow, err := sprintRowFlow(db.DB, id)
	if err != nil {
		return err
	}
	if st != "planned" {
		return refuse("planned のスプリントだけ始められます(%s): %s", st, id)
	}
	r, err := db.Exec(`UPDATE main.sprints SET state='active', started_at=?
		WHERE herdr_session=? AND id=? AND state='planned'
		AND NOT EXISTS (SELECT 1 FROM sprints WHERE project=? AND flow=? AND state='active')`, now, db.Session, strings.TrimPrefix(id, "S-"), project, flow)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		if flow != FlowOther {
			return refuse("project %s の流れ %s には active なスプリントがあります(先に tb sprint-close)", project, flow)
		}
		return refuse("project %s には active なスプリントがあります(先に tb sprint-close)", project)
	}
	return nil
}

// SprintForTask は sprint_for_task: project のタスクを入れられるスプリントの番号(閉じたもの・別の project のものは断る)。
func SprintForTask(db *sql.DB, id, project string) (string, error) {
	if err := NeedSprint(id); err != nil {
		return "", err
	}
	n := strings.TrimPrefix(id, "S-")
	var st, p string
	err := db.QueryRow(`SELECT state, project FROM sprints WHERE id=?`, n).Scan(&st, &p)
	if err == sql.ErrNoRows {
		return "", refuse("スプリントが見つかりません: %s", id)
	}
	if err != nil {
		return "", err
	}
	if p != project {
		return "", invalid("スプリント %s は project %s のものです(タスクは %s)", id, p, project)
	}
	if st == "closed" {
		return "", invalid("閉じたスプリントには入れられません: %s", id)
	}
	return n, nil
}

// SprintClose はスプリントを閉じ、終わっていないタスクを carry(空ならバックログ)へ移す。移した件数を返す。
func SprintClose(db *store.DB, sts StatusSet, id, carry, now string) (int64, error) {
	st, project, err := SprintRow(db.DB, id)
	if err != nil {
		return 0, err
	}
	if st == "closed" {
		return 0, refuse("すでに閉じています: %s", id)
	}
	to := ""
	if carry != "" {
		if carry == id {
			return 0, invalid("sprint-close: 同じスプリントには移せません")
		}
		if to, err = SprintForTask(db.DB, carry, project); err != nil {
			return 0, err
		}
	}
	n := strings.TrimPrefix(id, "S-")
	// 閉じる側・移す先が閉じていないことを書く時点で確かめる(並行した close と競っても二重に動かさない)。?3 = 閉じる側、?4 = 移す先(空ならバックログ)
	ok := "EXISTS (SELECT 1 FROM main.sprints WHERE herdr_session=?1 AND id=?3 AND state!='closed')" +
		" AND (?4='' OR EXISTS (SELECT 1 FROM main.sprints WHERE herdr_session=?1 AND id=?4 AND state!='closed'))"
	ctx := context.Background()
	db.RaceHook()
	var moved, closed int64
	if err := store.WriteTx(ctx, db.DB, func(conn *sql.Conn) error {
		r, err := conn.ExecContext(ctx, "UPDATE main.tasks SET sprint_id=NULLIF(?4,''), updated_at=?2 WHERE herdr_session=?1 AND sprint_id=?3"+
			" AND status NOT IN ("+sts.SQLList("done", "cancelled")+") AND "+ok, db.Session, now, n, to)
		if err != nil {
			return err
		}
		moved, _ = r.RowsAffected()
		r, err = conn.ExecContext(ctx, "UPDATE main.sprints SET state='closed', closed_at=?2 WHERE herdr_session=?1 AND id=?3 AND "+ok, db.Session, now, n, to)
		if err != nil {
			return err
		}
		closed, _ = r.RowsAffected()
		return nil
	}); err != nil {
		return 0, err
	}
	if closed != 1 {
		dest := carry
		if dest == "" {
			dest = "移す先"
		}
		return 0, refuse("sprint-close: %s か %s が並行して閉じられました", id, dest)
	}
	return moved, nil
}
