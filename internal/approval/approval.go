package approval

import (
	"database/sql"
	"strings"

	"github.com/imohiyoko/herdrorchestrator/internal/agents"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/config"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/perms"
)

// 承認の判定(taskboard/lib/approvals.sh の grant_of / org_* / approval_of)。判定そのものは設定 policy(internal/kernel/perms の Judge / Authorize。ADR 0007)。

// orgDepth は ORG_DEPTH(上へたどる段数の上限)。
const orgDepth = 16

// Judge は 1 回の判定(役割は判定の間 1 回だけ引いて固定する。bash の role_pin)。
type Judge struct {
	DB      *sql.DB
	Session string
	Roles   *agents.Roles
	warned  bool
}

// NewJudge は今のセッションの判定。
func NewJudge(db *sql.DB, session string) *Judge {
	return &Judge{DB: db, Session: session, Roles: agents.NewRoles(db, session)}
}

// text は config_text の本文を行に(設定が無ければ nil)。
func (j *Judge) text(key string) ([]string, bool) {
	body, _, ok := config.Lookup(j.DB, j.Session, key)
	if !ok {
		return nil, false
	}
	if body == "" {
		return nil, true
	}
	return strings.Split(body, "\n"), true
}

func trim(s string) string { return config.Trim(s) }

func cutHash(s string) string {
	if i := strings.IndexByte(s, '#'); i >= 0 {
		return s[:i]
	}
	return s
}

// parentOf は org の「-> ~parent」に使う 1 体の親: 立てた親(spawned_by)がまだ親(agent_parents)ならそれ、
// 外されていれば親のうち名前の順で最初のもの。組織図の上司は 1 人のまま(ADR 0012)。読めなければ ok=false。
func (j *Judge) parentOf(name string) (string, bool) {
	ps, ok := j.parentsOf(name)
	if !ok || len(ps) == 0 {
		return "", ok
	}
	var sby string
	if err := j.DB.QueryRow(`SELECT COALESCE(spawned_by,'') FROM agents WHERE name=?`, name).Scan(&sby); err != nil && err != sql.ErrNoRows {
		return "", false
	}
	for _, p := range ps {
		if p == sby {
			return p, true
		}
	}
	return ps[0], true
}

// parentsOf は今の親(agent_parents。名前の順)。子の行が 1 つも無ければ(表の無い古い DB、表より前に台帳へ入った行)
// 立てた親(spawned_by)だけ。子の親は何体でもよく、~child / ~parent / ~sibling / ~descendant は「親のうち誰か」で当たる(ADR 0012)。
// 読めなければ ok=false。
func (j *Judge) parentsOf(name string) ([]string, bool) {
	var out []string
	rows, err := j.DB.Query(`SELECT parent FROM agent_parents WHERE child=? ORDER BY parent`, name)
	if err == nil {
		for rows.Next() {
			var p string
			if rows.Scan(&p) != nil {
				rows.Close()
				return nil, false
			}
			if p != "" {
				out = append(out, p)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, false
		}
		if len(out) > 0 {
			return out, true
		}
	} else if !strings.Contains(err.Error(), "no such table") {
		return nil, false
	}
	var p string
	err = j.DB.QueryRow(`SELECT COALESCE(spawned_by,'') FROM agents WHERE name=?`, name).Scan(&p)
	if err == sql.ErrNoRows || (err == nil && p == "") {
		return nil, true
	}
	if err != nil {
		return nil, false
	}
	return []string{p}, true
}

// Parents は今の親(agent_parents。表が無ければ spawned_by)。読めなければ ok=false。
func (j *Judge) Parents(name string) ([]string, bool) { return j.parentsOf(name) }

// Relation は grant_relation: 0 当たる / 1 当たらない / 2 台帳を読めず確かめられない。
func (j *Judge) Relation(a, b, rel string) int {
	yes := func(c bool) int {
		if c {
			return 0
		}
		return 1
	}
	has := func(xs []string, s string) bool {
		for _, x := range xs {
			if x == s {
				return true
			}
		}
		return false
	}
	switch rel {
	case "~child":
		ps, ok := j.parentsOf(b)
		if !ok {
			return 2
		}
		return yes(a != "" && has(ps, a))
	case "~parent":
		ps, ok := j.parentsOf(a)
		if !ok {
			return 2
		}
		return yes(b != "" && has(ps, b))
	case "~sibling":
		if a == b {
			return 1
		}
		pa, ok := j.parentsOf(a)
		if !ok {
			return 2
		}
		pb, ok := j.parentsOf(b)
		if !ok {
			return 2
		}
		for _, p := range pa {
			if has(pb, p) {
				return 0
			}
		}
		return 1
	case "~descendant":
		// b から親を上へたどって a に着くか(親が複数なら全部の道。輪は seen で止める)
		seen := map[string]bool{b: true}
		cur := []string{b}
		for i := 0; i < orgDepth && len(cur) > 0; i++ {
			var next []string
			for _, x := range cur {
				ps, ok := j.parentsOf(x)
				if !ok {
					return 2
				}
				for _, p := range ps {
					if p == a {
						return 0
					}
					if !seen[p] {
						seen[p] = true
						next = append(next, p)
					}
				}
			}
			cur = next
		}
		return 1
	case "~report", "~subordinate", "~manager", "~superior", "~peer":
		return j.OrgRelation(a, b, rel)
	}
	return 1
}

// ManagerOf は org_manager_of: 上司の名前(rc 0)。上司がいなければ 1、役割や親を確かめられない行に先に当たったら 2。
func (j *Judge) ManagerOf(who string) (string, int) {
	lines, ok := j.text("org")
	if !ok {
		return "", 1
	}
	for _, line := range lines {
		line = trim(cutHash(line))
		l, r, ok := strings.Cut(line, "->")
		if !ok {
			continue
		}
		l, r = trim(l), trim(r)
		if l == "" || r == "" || strings.ContainsFunc(r, config.IsSpace) {
			continue
		}
		switch j.Roles.Match(who, l) {
		case 2:
			return "", 2
		case 1:
			continue
		}
		if r == "~parent" {
			p, ok := j.parentOf(who)
			if !ok {
				return "", 2
			}
			if p == "" {
				continue
			}
			r = p
		}
		if r == who {
			continue
		}
		return r, 0
	}
	return "", 1
}

// Chain は org_chain: 上司を上へ順に(循環したら止める)。役割を確かめられなければ ok=false。
func (j *Judge) Chain(who string) ([]string, bool) {
	seen := map[string]bool{who: true}
	var out []string
	x := who
	for i := 0; i < orgDepth; i++ {
		m, rc := j.ManagerOf(x)
		if rc != 0 {
			return out, rc != 2
		}
		if seen[m] {
			return out, true
		}
		seen[m] = true
		out = append(out, m)
		x = m
	}
	return out, true
}

// OrgRelation は org_relation: 0 当たる / 1 当たらない / 2 確かめられない。
func (j *Judge) OrgRelation(a, b, rel string) int {
	if a == b {
		return 1
	}
	yes := func(c bool) int {
		if c {
			return 0
		}
		return 1
	}
	in := func(xs []string, s string) bool {
		for _, x := range xs {
			if x == s {
				return true
			}
		}
		return false
	}
	switch rel {
	case "~report":
		x, rc := j.ManagerOf(b)
		if rc != 0 {
			return rc
		}
		return yes(x == a)
	case "~manager":
		x, rc := j.ManagerOf(a)
		if rc != 0 {
			return rc
		}
		return yes(x == b)
	case "~subordinate":
		c, ok := j.Chain(b)
		if !ok {
			return 2
		}
		return yes(in(c, a))
	case "~superior":
		c, ok := j.Chain(a)
		if !ok {
			return 2
		}
		return yes(in(c, b))
	case "~peer":
		x, rc := j.ManagerOf(a)
		if rc != 0 {
			return rc
		}
		y, rc := j.ManagerOf(b)
		if rc == 2 {
			return 2
		}
		if rc != 0 {
			return 1
		}
		return yes(x == y)
	}
	return 1
}

// matcher は判定の間の役割を固定した照合(bash の role_pin)。
func (j *Judge) matcher() perms.Matcher {
	return perms.Matcher{Name: j.Roles.Match, Rel: j.Relation}
}

// LegacyWarn は古い権限の設定(approvals / grants)が残っていれば、その出どころを返す(bash の perm_legacy_warn。読まない)。
func LegacyWarn(db *sql.DB, session string) string {
	var left []string
	for _, k := range []string{"approvals", "grants"} {
		if _, src, ok := config.Lookup(db, session, k); ok {
			left = append(left, k+"("+src+")")
		}
	}
	if len(left) == 0 {
		return ""
	}
	return "tb: 古い権限の設定が残っています(もう読みません): " + strings.Join(left, " ") + "。人が tb policy import で設定 policy に移して消してください(ADR 0007)"
}

// Warn は判定のときに 1 回だけ LegacyWarn を出す先(herdrctl tb の入口が stderr を入れる)。
var Warn func(msg string)

func (j *Judge) warn() {
	if j.warned || Warn == nil {
		return
	}
	j.warned = true
	if m := LegacyWarn(j.DB, j.Session); m != "" {
		Warn(m)
	}
}

// GrantOf は grant_of: policy の行が主体にその操作を許していれば(当たる行のいちばん厳しい効果が allow)、その行と true。既定の表は見ない。
func (j *Judge) GrantOf(who, op, target string) (string, bool) {
	if who == "" || who == "human" {
		return "", false
	}
	j.warn()
	g, readErr, _ := perms.Judge(j.DB, j.Session, who, nil, op, target, j.matcher())
	if readErr != "" || !g.Granted() {
		return "", false
	}
	return g.BRule, true
}

// HumanOK は既定では人だけの操作(human:<op>)を who がしてよいか。人は常に通る。agent と system は policy の行
// (操作名を human: から書いた行)で明示に allow されたときだけ(既定の表は deny)。rule は根拠の行(人なら空)。
func (j *Judge) HumanOK(who, op, target string) (rule string, ok bool) {
	if who == "human" {
		return "", true
	}
	return j.GrantOf(who, perms.HumanPrefix+op, target)
}

// Authorize は approval_of の効果(allow / ask / deny)と根拠。act は古い形の操作名(send:task:w1 など)。
// by(実行する agent)が空なら主体の無い判定(主体 * の行だけ)。
func (j *Judge) Authorize(act, by string) (tier, rule string) {
	j.warn()
	op, target := perms.SplitAct(act)
	return perms.Authorize(j.DB, j.Session, by, op, target, j.matcher())
}

// Of は approval_of: 値(allow|ask|deny)と根拠の行。
func (j *Judge) Of(act, by string) (value, rule string) {
	tier, rule := j.Authorize(act, by)
	return Value(tier), rule
}

// Value は効果を approval の値(allow / ask / deny)にする。
func Value(tier string) string {
	switch tier {
	case "allow", "deny":
		return tier
	}
	return "ask"
}
