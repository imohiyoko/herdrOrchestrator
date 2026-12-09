// Package perms は tb の認可(主体 × 操作 × 対象 → allow / ask / deny。ADR 0006 / ADR 0007。taskboard/lib/perms.sh)。
// 既定は taskboard/perms/commands.tbl(コマンド)と ops.tbl(コマンドの中の操作)。どちらも埋め込み。人が変えるのは設定 policy の行だけ(<主体> <操作> <対象> = <効果>)。
// 主体は @<役割> だけ。当たる行のうち役割の優先度がいちばん高い行で決め、同じ優先度の中は厳しい方(ADR 0011)。
// 既定の表は @default(いちばん低い役割)の組み込みの行。人は常に通る。
package perms

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"

	tblperms "github.com/imohiyoko/herdrorchestrator/taskboard/perms"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/config"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/identity"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/util"
)

// Tiers は効果(緩い順)。ask は承認待ち。承認できるのは人と、policy の approve:<操作> を許された agent。
var Tiers = []string{"allow", "ask", "deny"}

// legacyAsk は前の効果(承認できる人を効果で分けていた)。読むときは ask と同じ。書く(tb config set など)ときは断る。
var legacyAsk = map[string]bool{"ask-any": true, "ask-human": true}

// Rank は効果の順位(知らない値は deny)。
func Rank(t string) int {
	if legacyAsk[t] {
		t = "ask"
	}
	for i, x := range Tiers {
		if x == t {
			return i
		}
	}
	return len(Tiers) - 1
}

// Row は表の 1 行。
type Row struct {
	Path, Op, Default, Floor, Where string
}

// Table は読み込んだ表。
type Table struct {
	Rows   []Row
	byPath map[string]Row
	byOp   map[string]Row
}

// Parse は commands.tbl の本文を読む(壊れた行は飛ばす。bash の perm_load と同じ)。
func Parse(body string) *Table {
	t := &Table{byPath: map[string]Row{}, byOp: map[string]Row{}}
	for _, line := range strings.Split(body, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(line)
		if len(f) != 5 {
			continue
		}
		r := Row{f[0], f[1], f[2], f[3], f[4]}
		t.Rows = append(t.Rows, r)
		t.byPath[r.Path] = r
		t.byOp[r.Op] = r
	}
	return t
}

var std = Parse(tblperms.Commands)

// Std は埋め込みの表。
func Std() *Table { return std }

// PathOf は長いほうの道(3 語 → 2 語 → 1 語)で当たった行。
func (t *Table) PathOf(words []string) (Row, bool) {
	for n := 3; n >= 1; n-- {
		if len(words) < n {
			continue
		}
		if r, ok := t.byPath[strings.Join(words[:n], ".")]; ok {
			return r, true
		}
	}
	return Row{}, false
}

// Op は操作名の行。
func (t *Table) Op(op string) (Row, bool) { r, ok := t.byOp[op]; return r, ok }

// NameMatch は名前とパターン(名前の glob か @<役割>)の照合: 0 一致 / 1 不一致 / 2 確かめられない。
// 役割は機能の層が入れる(herdrctl tb の入口。bash は PERM_NAME_MATCH)。nil なら @<役割> は確かめられない。
var NameMatch func(db *sql.DB, session, name, pat string) int

func nameMatch(db *sql.DB, session, name, pat string) int {
	if pat == "*" {
		return 0
	}
	if NameMatch != nil {
		return NameMatch(db, session, name, pat)
	}
	if strings.HasPrefix(pat, "@") {
		return 2
	}
	if util.Glob(pat, name) {
		return 0
	}
	return 1
}

// RelMatch は主体と対象の関係(~child / ~report など)の照合: 0 当たる / 1 当たらない / 2 確かめられない。
// 台帳と組織図を読むので機能の層が入れる(herdrctl tb の入口。bash は PERM_REL_MATCH)。nil なら関係は確かめられない。
var RelMatch func(db *sql.DB, session, a, b, rel string) int

// Matcher は行の主体・対象の照合に使う関数(nil なら既定の NameMatch / RelMatch)。
// 1 回の判定の間、役割を固定したいとき(approval.Judge)は自分の関数を渡す。
type Matcher struct {
	Name func(name, pat string) int
	Rel  func(a, b, rel string) int
}

func (m Matcher) name(db *sql.DB, session, name, pat string) int {
	if pat == "*" {
		return 0
	}
	if strings.HasPrefix(name, "@") { // policy:<操作> の対象は行の主体(@<役割>)そのもの。役割の持ち主ではなく、書き方を glob で比べる
		if util.Glob(pat, name) {
			return 0
		}
		return 1
	}
	if strings.HasPrefix(pat, "@") { // @default と @agent:<名前> は台帳を見ずに決まる。残りの役割だけを台帳で確かめる
		var rest []string
		for _, w := range strings.Split(pat[1:], "+") {
			if w == "" || ImplicitRole(name, w) {
				continue
			}
			if w == DefaultRole || strings.HasPrefix(w, AgentRolePrefix) { // ほかの agent の専用の役割は持てない
				return 1
			}
			rest = append(rest, w)
		}
		if len(rest) == 0 {
			return 0
		}
		pat = "@" + strings.Join(rest, "+")
	}
	if m.Name != nil {
		return m.Name(name, pat)
	}
	return nameMatch(db, session, name, pat)
}

// targetMatch は bash の perm_target_match。
func (m Matcher) targetMatch(db *sql.DB, session, who, target, t string) int {
	if t == "*" {
		return 0
	}
	if target == "" || target == anySubject {
		return 1 // 対象の無い操作と主体 * の行(policy:<操作>)に当たるのは * の行だけ(?* などの glob にも当てない)
	}
	switch {
	case t == "self":
		if who != "" && who == target {
			return 0
		}
		return 1
	case strings.HasPrefix(t, "~"):
		if who == "" {
			return 1
		}
		if m.Rel != nil {
			return m.Rel(who, target, t)
		}
		if RelMatch != nil {
			return RelMatch(db, session, who, target, t)
		}
		return 2
	}
	if t == target { // 対象そのものが名前のパターン(policy:<操作> の対象は行の主体。* や @役割 も書いたとおりに当てる)
		return 0
	}
	return m.name(db, session, target, t)
}

// 役割の優先度(ADR 0011)。policy の行の主体は @<役割> だけ(と system:<名前>)。当たる行のうち、主体の役割の優先度が
// いちばん高い行で決め、同じ優先度の行どうしは厳しい方が勝つ。どの agent も @default(いちばん低い)と
// @agent:<自分の名前>(いちばん高い)を必ず持ち、外せない。優先度は設定 role-priority(<役割> = <整数>。無ければ 0)。
const (
	PriorityDefault = math.MinInt32 // @default
	PriorityAgent   = math.MaxInt32 // @agent:<名前>
)

// DefaultRole はすべての agent が持つ、優先度がいちばん低い役割。既定の表(commands.tbl・ops.tbl)はこの役割の組み込みの行で、
// policy の @default の行がそれを上書きする。
const DefaultRole = "default"

// AgentRolePrefix は agent ごとの専用の役割(@agent:<名前>。優先度がいちばん高い)。
const AgentRolePrefix = "agent:"

// ImplicitRole は agent name が必ず持つ役割に、役割の glob want が当たるか(@default と @agent:<name>)。
func ImplicitRole(name, want string) bool {
	return util.Glob(want, DefaultRole) || (name != "" && util.Glob(want, AgentRolePrefix+name))
}

// LegacySubject は ADR 0011 より前の主体(* / agent 名 / 名前の glob)。もう効かない(tb policy import が @default / @agent:<名前> に変える)。
func LegacySubject(s string) bool {
	return !strings.HasPrefix(s, "@") && !strings.HasPrefix(s, "system:") && s != "human"
}

// Priorities は設定 role-priority の値(役割名 → 優先度)。
type Priorities map[string]int

// LoadPriorities は設定 role-priority を読む(壊れた行は飛ばす)。readErr は読めなかったとき。
func LoadPriorities(db *sql.DB, session string) (Priorities, string) {
	p := Priorities{}
	if db == nil {
		return p, ""
	}
	body, _, found, re := config.LookupStrict(db, session, "role-priority")
	if re != "" || !found {
		return p, re
	}
	for _, line := range config.Lines(body) {
		l := config.Trim(config.StripComment(line))
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(config.Trim(v))
		if err != nil {
			continue
		}
		p[config.Trim(k)] = n
	}
	return p, ""
}

// Of は主体 @<役割>[+<役割>...] の行の優先度(いちばん高い役割のもの)。
func (p Priorities) Of(subject string) int {
	best, first := 0, true
	for _, r := range strings.Split(strings.TrimPrefix(subject, "@"), "+") {
		n := p[r]
		switch {
		case r == DefaultRole:
			n = PriorityDefault
		case strings.HasPrefix(r, AgentRolePrefix):
			n = PriorityAgent
		}
		if first || n > best {
			best, first = n, false
		}
	}
	return best
}

// ValidatePriorities は設定 role-priority の本文の誤り(無ければ空)。
func ValidatePriorities(body string) string {
	var bad strings.Builder
	for i, line := range config.Lines(body) {
		l := config.Trim(config.StripComment(line))
		if l == "" {
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		k, v = config.Trim(k), config.Trim(v)
		n, err := strconv.Atoi(v)
		switch {
		case !ok || k == "" || strings.ContainsAny(k, " \t@+"):
			fmt.Fprintf(&bad, "%d 行目: <役割> = <整数> の形ではありません(役割に @ は付けない): %s\n", i+1, l)
		case err != nil:
			fmt.Fprintf(&bad, "%d 行目: 優先度は整数です: %s\n", i+1, v)
		case k == DefaultRole || strings.HasPrefix(k, AgentRolePrefix):
			fmt.Fprintf(&bad, "%d 行目: %s の優先度は固定です(default がいちばん低く、agent:<名前> がいちばん高い)\n", i+1, k)
		case n == PriorityDefault || n == PriorityAgent:
			fmt.Fprintf(&bad, "%d 行目: その値は default / agent:<名前> のために取ってあります: %d\n", i+1, n)
		}
	}
	return bad.String()
}

// Judgement は設定 policy の行を当てた結果(bash の PJ_*)。
type Judgement struct {
	Best  int    // 確かめられた行のうち優先度がいちばん高い役割の行で、いちばん厳しい効果の順位(無ければ -1)
	BRule string // その行
	Unk   int    // 役割・関係を確かめられない行(Best の優先度以上)のいちばん厳しい順位(締める向きにだけ使う。無ければ -1)
	URule string
	Human bool // 呼び出し元が人(行は見ない)
}

var reSystemSubject = regexp.MustCompile(`^system:[a-z*][a-z0-9*-]*$`)

// Caller は Judge の主体に「今の呼び出し元」を渡す印(行の操作名が当たったときに初めて whoFn で引く)。
const Caller = "@caller"

// Judge は bash の perm_judge。主体 who は agent 名 / "human" / ""(主体の無い判定。主体 * の行だけ)/ Caller。
// 対象 target は名前 / ""(対象の無い操作。対象 * の行だけ)/ "*"(行の対象を見ない)。
// readErr は設定を読めなかったとき(呼ぶ側が deny にする)。
func Judge(db *sql.DB, session, who string, whoFn func() (string, error), op, target string, m Matcher) (j Judgement, readErr string, err error) {
	j = Judgement{Best: -1, Unk: -1}
	if who == "human" && identity.System != "" { // 人の端末の外から scheduler などが呼んだ
		who = identity.System
	}
	if who == "human" {
		j.Human = true
		return j, "", nil
	}
	// 当たる行を、主体の役割の優先度ごとに集める。最後に、確かめられた行のうち優先度がいちばん高いもので決める
	// (同じ優先度の中は厳しい方が勝つ)。system: の行は system の主体にだけ当たり、優先度は持たない(0)。
	type cand struct {
		pri, rk int
		rule    string
	}
	var hits, unks []cand
	hit := func(pri, rk int, r string) { hits = append(hits, cand{pri, rk, r}) }
	unk := func(pri, rk int, r string) { unks = append(unks, cand{pri, rk, r}) }
	fold := func() {
		top, found := 0, false
		for _, c := range hits {
			if !found || c.pri > top {
				top, found = c.pri, true
			}
		}
		for _, c := range hits {
			if c.pri == top && c.rk > j.Best {
				j.Best, j.BRule = c.rk, c.rule
			}
		}
		// 役割・関係を確かめられない行は、決めた優先度以上のものだけが締める(その行が決めた行を上書きしうるため)
		for _, c := range unks {
			if (!found || c.pri >= top) && c.rk > j.Unk {
				j.Unk, j.URule = c.rk, c.rule
			}
		}
	}
	var pri Priorities
	sys := func() (Judgement, string, error) { // system: の行が当たらなければ人と同じ
		fold()
		if j.Best < 0 && (strings.HasPrefix(who, "system:") || (who == Caller && identity.System != "")) {
			j.Human = true
		}
		return j, "", nil
	}
	if db == nil {
		return sys()
	}
	body, _, found, re := config.LookupStrict(db, session, "policy")
	if re != "" {
		return j, re, nil
	}
	if !found {
		return sys()
	}
	pri, re = LoadPriorities(db, session)
	if re != "" {
		return j, re, nil
	}
	for _, line := range strings.Split(body, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		line = config.Trim(line)
		lhs, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = config.Trim(v)
		f := strings.Fields(lhs)
		if len(f) != 3 || !valid(v) {
			continue
		}
		s, o, tg := f[0], f[1], f[2]
		if !util.Glob(o, op) || s == "human" || !HumanOpRow(o, op) {
			continue
		}
		if who == Caller {
			if who, err = whoFn(); err != nil {
				return j, "", err
			}
			if who == "human" && identity.System != "" {
				who = identity.System
			}
			if who == "human" {
				j.Human = true
				return j, "", nil
			}
		}
		if LegacySubject(s) { // 前の主体(* / agent 名)の行がこの操作に当たれば、黙って無視せず止める(fail-closed。人は上で通る)
			if strings.HasPrefix(who, "system:") {
				continue // 前の主体の行は、前から system の主体には当たらない(system: の行だけ)
			}
			return j, "古い主体の行があります(" + legacyRows(body) + ")。人が tb policy import --apply で @default / @agent:<名前> に変えてください(ADR 0011)", nil
		}
		if strings.HasPrefix(who, "system:") || strings.HasPrefix(s, "system:") { // system の主体には system: の行だけ。関係(~ / self)は持たない
			if !strings.HasPrefix(who, "system:") || !strings.HasPrefix(s, "system:") || !util.Glob(s, who) ||
				strings.HasPrefix(tg, "~") || tg == "self" {
				continue
			}
			if target != "*" && m.targetMatch(db, session, "", target, tg) != 0 {
				continue
			}
			hit(0, Rank(v), "policy: "+s+" "+o+" "+tg+" = "+v)
			continue
		}
		mm := 0
		if who == "" { // 主体の無い判定(自動の解析など)は @default の行だけ
			if s != "@"+DefaultRole {
				continue
			}
		} else if mm = m.name(db, session, who, s); mm == 1 {
			continue
		}
		if target != "*" {
			switch m.targetMatch(db, session, who, target, tg) {
			case 1:
				continue
			case 2:
				mm = 2
			}
		}
		rk, pr := Rank(v), pri.Of(s)
		if mm == 0 {
			hit(pr, rk, "policy: "+s+" "+o+" "+tg+" = "+v)
		} else if mm == 2 {
			unk(pr, rk, "policy: "+s+" "+o+" "+tg+" = "+v+"(役割・関係を確かめられない)")
		}
	}
	return sys()
}

// Resolve は既定(tier, rule)に判定の結果を重ねる(bash の perm_resolve)。floor が空なら下限なし。
func (j Judgement) Resolve(tier, rule, floor string) (string, string) {
	if j.Best >= 0 {
		tier, rule = Tiers[j.Best], j.BRule
	}
	if j.Unk > Rank(tier) {
		tier, rule = Tiers[j.Unk], j.URule
	}
	if legacyAsk[floor] {
		floor = "ask"
	}
	if floor != "" && Rank(tier) < Rank(floor) {
		rule += "(下限 " + floor + " より緩いので " + floor + ")"
		tier = floor
	}
	return tier, rule
}

// HumanPrefix は既定では人だけの操作(human:<名前>。ops.tbl の既定は deny)の名前の頭。
const HumanPrefix = "human:"

// HumanOpRow は、policy の行の操作名 o を操作 op に当ててよいか。human: の操作には、操作名を human: から書いた行だけが当たる
// (前からある * や agent:* のような広い行で、人だけの操作まで黙って開かないように)。
func HumanOpRow(o, op string) bool {
	return !strings.HasPrefix(op, HumanPrefix) || strings.HasPrefix(o, HumanPrefix)
}

// Granted は行で明示した許可か(bash の grant_of: 当たる行のいちばん厳しい効果が allow で、確かめられない行が締めていない)。
func (j Judgement) Granted() bool { return j.Best == 0 && j.Unk <= 0 }

// Tier は今の呼び出し元に効く効果と根拠(bash の perm_tier。コマンドの操作)。db が nil なら設定を見ない。
// who は呼び出し元(人なら "human")を返す。policy の行が操作に当たったときだけ呼ぶ(herdr に聞かずに済むように)。
// human が返ったら、判定はしない(Enforce が通す)。対象は今は無い(対象 * の行だけが当たる)。
func (t *Table) Tier(db *sql.DB, session, op, target string, who func() (string, error)) (tier, rule string, err error) {
	r, ok := t.byOp[op]
	if !ok {
		return "deny", "(表に無い操作: deny)", nil
	}
	tier, rule = r.Default, "既定 "+r.Default
	j, readErr, err := Judge(db, session, Caller, who, op, target, Matcher{})
	if err != nil {
		return "", "", err
	}
	// 設定を読めない(ファイルの読み取りや DB の問い合わせが失敗した)ときは、設定が無いのとは分けて deny(fail-closed)
	if readErr != "" {
		return "deny", "(設定 policy を読めない: " + readErr + ")", nil
	}
	if j.Human {
		if identity.System != "" {
			return "allow", "(" + identity.System + " に当たる system: の行が無いので、人と同じく通る)", nil
		}
		return tier, rule, nil
	}
	tier, rule = j.Resolve(tier, rule, r.Floor)
	return tier, rule, nil
}

// TierFor は主体 who("human" / agent 名 / "system:<名前>")に効くコマンドの操作の効果と根拠(ADR 0008)。
// Tier と違い、主体は引数だけで決め、pane や identity.System を見ない(アプリケーション API の門が使う)。
func (t *Table) TierFor(db *sql.DB, session, who, op, target string) (tier, rule string) {
	r, ok := t.byOp[op]
	if !ok {
		return "deny", "(表に無い操作: deny)"
	}
	if who == "human" {
		return "allow", "(人は常に通る)"
	}
	if who == "" || who == Caller {
		return "deny", "(主体が無い: deny)"
	}
	j, readErr, _ := Judge(db, session, who, nil, op, target, Matcher{})
	if readErr != "" {
		return "deny", "(設定 policy を読めない: " + readErr + ")"
	}
	if j.Human { // system: の行が当たらなかった system
		return "allow", "(" + who + " に当たる system: の行が無いので、人と同じく通る)"
	}
	return j.Resolve(r.Default, "既定 "+r.Default, r.Floor)
}

// TierFor は commands.tbl の表での Table.TierFor。
func TierFor(db *sql.DB, session, who, op, target string) (tier, rule string) {
	return std.TierFor(db, session, who, op, target)
}

// RowOf は commands.tbl の操作名 op の行(無ければ false)。
func RowOf(op string) (Row, bool) {
	r, ok := std.byOp[op]
	return r, ok
}

// opRow は ops.tbl の 1 行(コマンドの中の操作の既定。上から最初に当たった行)。
type opRow struct{ pat, def string }

func parseOps(body string) []opRow {
	var out []opRow
	for _, line := range strings.Split(body, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		out = append(out, opRow{f[0], f[1]})
	}
	return out
}

var stdOps = parseOps(tblperms.Ops)

// OpDefault はコマンドの中の操作の既定(bash の perm_op_default。当たらなければ deny)。
func OpDefault(op string) string {
	for _, r := range stdOps {
		if util.Glob(r.pat, op) {
			return r.def
		}
	}
	return "deny"
}

// OpsAllowDefaults は既定が allow の操作名のパターン(tb policy import の変換が使う)。
func OpsAllowDefaults() []string {
	var out []string
	for _, r := range stdOps {
		if r.def == "allow" {
			out = append(out, r.pat)
		}
	}
	return out
}

// SplitAct は古い形の操作名(send:task:w1 など)を操作名と対象に分ける(bash の perm_split_act。対象が無ければ空)。
func SplitAct(a string) (op, target string) {
	for _, p := range []string{"role:", "alert:", "proxy:", "setup:"} {
		if strings.HasPrefix(a, p) {
			return a, ""
		}
	}
	if rest, ok := strings.CutPrefix(a, "agent:slash:"); ok {
		if c, t, ok := strings.Cut(rest, ":"); ok {
			return "agent:slash:" + c, t
		}
	}
	first, rest, ok := strings.Cut(a, ":")
	if !ok {
		return a, ""
	}
	second, t, ok := strings.Cut(rest, ":")
	if !ok {
		return a, ""
	}
	return first + ":" + second, t
}

// Authorize はコマンドの中の操作の効果と根拠(bash の perm_authorize)。主体の書き方は Judge と同じ(人なら allow)。
func Authorize(db *sql.DB, session, who, op, target string, m Matcher) (tier, rule string) {
	if who == "human" && identity.System == "" {
		return "allow", "(人は常に通る)"
	}
	def := OpDefault(op)
	j, readErr, _ := Judge(db, session, who, nil, op, target, m)
	if readErr != "" {
		return "deny", "(設定 policy を読めない: " + readErr + ")"
	}
	if j.Human { // system: の行が当たらなかった system も
		return "allow", "(人は常に通る)"
	}
	return j.Resolve(def, "既定 "+def, "")
}

// Relations は policy の対象に書ける関係。
var Relations = map[string]bool{"~child": true, "~descendant": true, "~parent": true, "~sibling": true,
	"~report": true, "~subordinate": true, "~manager": true, "~superior": true, "~peer": true}

func valid(v string) bool {
	if legacyAsk[v] {
		return true
	}
	for _, x := range Tiers {
		if x == v {
			return true
		}
	}
	return false
}

// Denied は止めた理由と終了コード(1 = 人だけ・確かめられない、20 = 承認が要る)。
type Denied struct {
	Code int
	Msg  string
	// Queued は ask で承認待ちに積んだときの ID(Q-<n>)。積んでいなければ空。
	Queued string
}

func (d *Denied) Error() string { return d.Msg }

// Enforce は効果で止めるか決める(bash の perm_enforce)。人の端末(pane なし・pane に agent がいない)なら常に通す。
func Enforce(op, tier, rule, what string) error { return EnforceTarget(op, "*", tier, rule, what) }

// Queue は ask で止めたコマンドを承認待ちに積む(herdrctl tb の入口が入れる)。積んだ承認待ちの ID(Q-<n>)を返す。nil なら積まない。
var Queue func(op, target, rule, what string) (string, error)

// Record は agent の呼び出しの allow / deny を、承認待ちの表に決まった行(Q-<n>)として残す(herdrctl tb の入口が入れる)。
// allow は policy が許可した記録だけ(標準入力は読まない)。deny は人が例外として承認できるよう、引数と標準入力ごと残す。
// 残せなかったときは空を返す(allow は止めない。deny はもともと止まる)。nil なら残さない。
var Record func(tier, op, target, rule, what string) string

// Approved は承認済みの依頼を実行しているとき(tb approval approve / run が立てる。ask は通す。deny は ApprovedDeny の操作だけ通す)。
var Approved bool

// ApprovedDeny は、人が deny を例外として承認した依頼の操作名(その操作の deny だけを通す。空なら deny は通さない)。
var ApprovedDeny string

// EnforceTarget は Enforce に操作の対象を足したもの(承認待ちのラベルに使う)。
func EnforceTarget(op, target, tier, rule, what string) error {
	if Approved && (tier == "allow" || tier == "ask" || (tier == "deny" && ApprovedDeny != "" && op == ApprovedDeny)) {
		return nil // 承認済みの依頼の実行(その Q-<n> に記録がある。もう 1 行は残さない)
	}
	pane := identityPane()
	if pane == "" && identity.System == "" {
		return nil
	}
	if tier == "allow" {
		if Record != nil {
			Record("allow", op, target, rule, what)
		}
		return nil
	}
	n := identity.System // scheduler など(system: の行で締められた)
	if pane != "" {
		var err error
		if n, err = identity.PaneOwnerName(pane); err != nil {
			return &Denied{Code: 1, Msg: what + ": herdr agent list に失敗したため、人の端末からの実行か確かめられません"}
		}
	}
	if n == "" {
		return nil
	}
	return enforceName(n, op, target, tier, rule, what)
}

// EnforceAs は EnforceTarget の、主体を引数で受け取る形(ADR 0008。pane や identity.System を見ない)。
// who は "human" / agent 名 / "system:<名前>"。人は常に通る。空(主体が無い)は止める。効果は TierFor で決めたもの。
func EnforceAs(who, op, target, tier, rule, what string) error {
	if Approved && (tier == "allow" || tier == "ask" || (tier == "deny" && ApprovedDeny != "" && op == ApprovedDeny)) {
		return nil
	}
	if who == "human" {
		return nil
	}
	if who == "" || who == Caller { // 主体の無い呼び出しは通さない(fail-closed)
		return &Denied{Code: 1, Msg: what + ": 呼び出し元の主体が無いため実行しません"}
	}
	if tier == "allow" {
		if Record != nil {
			Record("allow", op, target, rule, what)
		}
		return nil
	}
	return enforceName(who, op, target, tier, rule, what)
}

// enforceName は agent(または system:<名前>)n の呼び出しを ask / deny で止める(allow は呼ぶ側で通してある)。
func enforceName(n, op, target, tier, rule, what string) error {
	switch tier {
	case "ask":
		msg := what + " は承認が要ります(" + op + " = " + tier + "。" + rule + ")"
		if Queue != nil {
			id, err := Queue(op, target, rule, what)
			if err != nil {
				return &Denied{Code: 20, Msg: msg + "。承認待ちに積めませんでした(" + err.Error() + ")。人が自分の端末で実行してください(agent '" + n + "')"}
			}
			return &Denied{Code: 20, Msg: msg + "。承認待ち " + id + " に積みました(承認されると知らせが届き、tb approval run " + id + " で 1 回だけ実行できます。決まったかは tb approval history --mine でも見られます)(agent '" + n + "')", Queued: id}
		}
		return &Denied{Code: 20, Msg: msg + "。承認待ちに積めないため実行しません。人が自分の端末で実行してください(agent '" + n + "')"}
	}
	note := ""
	if Record != nil && !strings.HasPrefix(op, "cmd:?:") {
		if id := Record("deny", op, target, rule, what); id != "" {
			note = "。記録 " + id + "(例外は人が tb approval approve " + id + " で許可できます)"
		}
	}
	if strings.HasPrefix(rule, "policy:") {
		return &Denied{Code: 1, Msg: what + " は実行できません(" + op + " = deny。" + rule + ")(agent '" + n + "')" + note}
	}
	return &Denied{Code: 1, Msg: what + " は人が自分の端末で実行します(agent '" + n + "' の pane からは実行できません)" + note}
}

// HumanPane は今の呼び出しが pane の外(人の端末)か。pane があっても agent がいなければ人だが、それは Enforce が herdr に聞いて決める。
// system:<名前>(scheduler など)は pane の外でも policy の system: の行を見るので、ここでは人にしない。
func HumanPane() bool { return identityPane() == "" && identity.System == "" }

// Gate は入口(bin/tb の main と herdrctl の Run)。場所が entry の行だけ確かめる。表に無いコマンドは deny。
// openDB は、設定 policy を読むときだけ呼ぶ(人の端末では DB を開かない)。
func Gate(args []string, openDB func() (*sql.DB, string, func(), error)) error {
	if len(args) == 0 {
		return nil
	}
	if HumanPane() {
		return nil
	}
	r, ok := std.PathOf(args)
	if !ok {
		return Enforce("cmd:?:"+args[0], "deny", "(表に無いコマンド)", "tb "+args[0])
	}
	if r.Where != "entry" || HumanPane() {
		return nil
	}
	return check(r.Op, "tb "+strings.ReplaceAll(r.Path, ".", " "), openDB)
}

// RequireHuman はコマンドの中の確かめ(bash の require_human。既定は人だけ)。what は "tb <語...>"。表に無い文面は deny(従来と同じ)。
func RequireHuman(what string, openDB func() (*sql.DB, string, func(), error)) error {
	if HumanPane() {
		return nil
	}
	r, ok := std.PathOf(strings.Fields(strings.TrimPrefix(what, "tb ")))
	if !ok {
		return Enforce("cmd:?:"+strings.TrimPrefix(what, "tb "), "deny", "(表に無い文面)", what)
	}
	return check(r.Op, what, openDB)
}

// OpenDB は openDB を渡さない呼び出し(サービスのパッケージの requireHuman)が設定 policy を読むための DB(herdrctl tb の入口が入れる)。
var OpenDB func() (*sql.DB, string, func(), error)

func check(op, what string, openDB func() (*sql.DB, string, func(), error)) error {
	if openDB == nil {
		openDB = OpenDB
	}
	if _, ok := std.byOp[op]; !ok {
		openDB = nil // 表に無い操作は設定を読んでも deny(DB を開かない)
	}
	var db *sql.DB
	session := ""
	if openDB != nil {
		d, s, done, err := openDB()
		if err != nil {
			return err
		}
		defer done()
		db, session = d, s
	}
	tier, rule, err := std.Tier(db, session, op, "", callerFn(what))
	if err != nil {
		return err
	}
	return Enforce(op, tier, rule, what)
}

// callerFn は今の呼び出し元(pane の agent 名。人と pane の外は "human"。Judge が system:<名前> に置き換える)。
func callerFn(what string) func() (string, error) {
	return func() (string, error) {
		if identityPane() == "" {
			return "human", nil
		}
		n, err := identity.PaneOwnerName(identityPane())
		if err != nil {
			return "", &Denied{Code: 1, Msg: what + ": herdr agent list に失敗したため、呼び出し元を確かめられません"}
		}
		if n == "" {
			return "human", nil
		}
		return n, nil
	}
}

// PolicyChange は policy の本文の差分の 1 行(足した行か消した行。効果を変えた行は両方に出る)。
type PolicyChange struct{ Subject, Op, Line string }

func policyRowsOf(body string) (keys []string, rows map[string]PolicyChange) {
	rows = map[string]PolicyChange{}
	for _, line := range config.Lines(body) {
		l := config.Trim(config.StripComment(line))
		lhs, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		f := strings.Fields(lhs)
		if len(f) != 3 {
			continue
		}
		k := strings.Join(f, " ") + " = " + config.Trim(v)
		keys = append(keys, k)
		rows[k] = PolicyChange{f[0], f[1], k}
	}
	return keys, rows
}

// PolicyDiff は old から new への行の差分(足した行・消した行。並べ替えとコメントは差分にしない)。
func PolicyDiff(old, new string) []PolicyChange {
	ok, orows := policyRowsOf(old)
	nk, nrows := policyRowsOf(new)
	count := map[string]int{}
	for _, k := range ok {
		count[k]++
	}
	for _, k := range nk {
		count[k]--
	}
	var out []PolicyChange
	seen := map[string]bool{}
	for _, k := range append(ok, nk...) {
		if count[k] == 0 || seen[k] {
			continue
		}
		seen[k] = true
		if r, has := orows[k]; has {
			out = append(out, r)
		} else {
			out = append(out, nrows[k])
		}
	}
	return out
}

// RequirePolicyWrite は policy を old から new に変える前の確かめ(人は常に通る)。
// 変わる行ごとに、呼び出し元に操作 policy:<行の操作> 対象 <行の主体> が許されているかを見る(既定は deny)。
// 権限の種類を並べた表は持たない: 行の操作名をそのまま使うので、新しく足した操作も同じ書き方で絞れる。
// 例: worker1 policy:send:* worker2 = allow(worker1 は worker2 の send:* の行だけを変えてよい)。
func RequirePolicyWrite(old, new, what string, openDB func() (*sql.DB, string, func(), error)) error {
	if HumanPane() {
		return nil
	}
	if len(PolicyDiff(old, new)) == 0 {
		return nil
	}
	if openDB == nil {
		openDB = OpenDB
	}
	var db *sql.DB
	session := ""
	if openDB != nil {
		d, s, done, err := openDB()
		if err != nil {
			return err
		}
		defer done()
		db, session = d, s
	}
	who, err := callerFn(what)()
	if err != nil {
		return err
	}
	return RequirePolicyWriteAs(db, session, who, old, new, what)
}

// RequirePolicyWriteAs は RequirePolicyWrite を主体 who("human" / agent 名 / "system:<名前>")で確かめる(アプリケーション API 用)。
// 人(human)は常に通る。
func RequirePolicyWriteAs(db *sql.DB, session, who, old, new, what string) error {
	if who == "human" {
		return nil
	}
	for _, c := range PolicyDiff(old, new) {
		op, target := "policy:"+c.Op, c.Subject
		if target == "*" {
			target = anySubject // Judge は対象 * を「行の対象を見ない」に使うので、主体 * の行は別の印で渡す(当たるのは対象 * の行だけ)
		}
		tier, rule := Authorize(db, session, who, op, target, Matcher{})
		if err := EnforceAs(who, op, c.Subject, tier, rule, what+"(変わる行: "+c.Line+")"); err != nil {
			var d *Denied
			if errors.As(err, &d) && d.Code == 1 && tier == "deny" && !strings.HasPrefix(rule, "policy:") {
				note := ""
				if i := strings.Index(d.Msg, "。記録 Q-"); i >= 0 {
					note = d.Msg[i:]
				}
				d.Msg = what + " は実行できません(変わる行: " + c.Line + ")。" + op + " を対象 " + c.Subject +
					" に許す行がありません(既定 deny。人が policy に書く: @<役割> " + op + " " + c.Subject + " = allow)(agent '" + who + "')" + note
			}
			return err
		}
	}
	return nil
}

// anySubject は主体 * の行を変えるときの対象(名前にもパターンにもならない文字列)。
const anySubject = "\x00*"

func identityPane() string { return getenv("HERDR_PANE_ID") }

var getenv = os.Getenv

// ValidatePolicy は config_validate_policy(tb config set / edit の前の検査)。
func ValidatePolicy(body string) string {
	var bad strings.Builder
	for i, line := range config.Lines(body) {
		l := config.Trim(config.StripComment(line))
		if l == "" {
			continue
		}
		lhs, v, ok := strings.Cut(l, "=")
		if !ok {
			fmt.Fprintf(&bad, "%d 行目: <主体> <操作> <対象> = <効果> の形ではありません: %s\n", i+1, l)
			continue
		}
		v = config.Trim(v)
		f := strings.Fields(lhs)
		if len(f) != 3 {
			fmt.Fprintf(&bad, "%d 行目: 主体・操作・対象の 3 つを空白で区切って書きます: %s\n", i+1, l)
			continue
		}
		if legacyAsk[v] {
			fmt.Fprintf(&bad, "%d 行目: %s は ask にまとめました(承認できる agent は approve:<操作> の行で決める): %s\n", i+1, v, l)
			continue
		}
		if !valid(v) {
			fmt.Fprintf(&bad, "%d 行目: 効果は allow / ask / deny のどれかです: %s\n", i+1, v)
			continue
		}
		if LegacySubject(f[0]) {
			fmt.Fprintf(&bad, "%d 行目: 主体は @<役割> だけです(全員は @default、1 体だけなら @agent:<名前>。ADR 0011): %s\n", i+1, f[0])
		} else if f[0] == "human" {
			fmt.Fprintf(&bad, "%d 行目: 主体 human の行は効きません(人は常に通る)\n", i+1)
		} else if strings.HasPrefix(f[0], "system:") && !reSystemSubject.MatchString(f[0]) {
			fmt.Fprintf(&bad, "%d 行目: system の主体は system:<名前>(英小文字・数字・-、glob の *)です: %s\n", i+1, f[0])
		}
		if strings.HasPrefix(f[1], "cmd:") && f[2] != "*" {
			fmt.Fprintf(&bad, "%d 行目: コマンドの操作(%s)の対象は * と書きます: %s\n", i+1, f[1], f[2])
		}
		if strings.HasPrefix(f[2], "~") && !Relations[f[2]] {
			fmt.Fprintf(&bad, "%d 行目: 知らない関係です(~child ~descendant ~parent ~sibling ~report ~subordinate ~manager ~superior ~peer): %s\n", i+1, f[2])
		}
	}
	return bad.String()
}

// InnerOps は古い approvals が見ていたコマンドの中の操作の族(bash の POLICY_INNER_OPS と同じ)。
var InnerOps = []string{"send:task", "send:info", "send:answer", "agent:new", "agent:stop", "agent:revive", "agent:spawn",
	"agent:compact", "agent:model", "agent:read", "agent:slash:*", "role:change", "alert:analyze", "proxy:read-only",
	"proxy:write", "proxy:external", "setup:*", "recipe:*"}

func opReserved(op string) bool {
	pre := op
	if i := strings.IndexAny(op, "*?\\["); i >= 0 {
		pre = op[:i]
	} else {
		return strings.HasPrefix(op, "cmd:") || strings.HasPrefix(op, "approve:") || strings.HasPrefix(op, "policy:") || strings.HasPrefix(op, HumanPrefix) || op == "agent:flag"
	}
	for _, r := range []string{"cmd:", "approve:", "policy:", HumanPrefix, "agent:flag"} {
		if strings.HasPrefix(r, pre) || strings.HasPrefix(pre, r) {
			return true
		}
	}
	return false
}

// OpsOf は古い形の操作名の glob を、policy に書く操作名にする。cmd:・approve:・agent:flag に当たりうる glob は
// 中の操作の族に絞る(そのまま書くと、前は当たらなかったコマンドや承認の委任まで許してしまう)。
func OpsOf(op string) []string {
	if !opReserved(op) {
		return []string{op}
	}
	var out []string
	for _, f := range InnerOps {
		if util.Glob(op, f) {
			out = append(out, f)
		}
	}
	return out
}

// legacyRows は前の主体(* / agent 名 / 名前の glob)の行の最初の数行(無ければ空)。
func legacyRows(body string) string {
	var out []string
	for _, line := range config.Lines(body) {
		l := config.Trim(config.StripComment(line))
		lhs, v, ok := strings.Cut(l, "=")
		if !ok || !valid(config.Trim(v)) {
			continue
		}
		if f := strings.Fields(lhs); len(f) == 3 && LegacySubject(f[0]) {
			if len(out) == 3 {
				out = append(out, "...")
				break
			}
			out = append(out, strings.Join(f, " "))
		}
	}
	return strings.Join(out, "; ")
}

// ConvertSubject は前の主体を ADR 0011 の主体にする(* → @default、agent 名・名前の glob → @agent:<名前>)。ほかはそのまま。
func ConvertSubject(s string) string {
	switch {
	case !LegacySubject(s):
		return s
	case s == "*":
		return "@" + DefaultRole
	}
	return "@" + AgentRolePrefix + s
}

// ConvertLegacy は policy の本文の、前の主体の行を変える(行の残りと注記はそのまま)。変えた行の数も返す。
func ConvertLegacy(body string) (string, int) {
	lines := strings.Split(body, "\n")
	n := 0
	for i, line := range lines {
		lead := len(line) - len(strings.TrimLeft(line, " \t"))
		rest := line[lead:]
		if rest == "" || strings.HasPrefix(rest, "#") {
			continue
		}
		end := strings.IndexAny(rest, " \t")
		if end < 0 || !strings.Contains(rest, "=") {
			continue
		}
		s := rest[:end]
		if c := ConvertSubject(s); c != s {
			lines[i] = line[:lead] + c + rest[end:]
			n++
		}
	}
	return strings.Join(lines, "\n"), n
}
