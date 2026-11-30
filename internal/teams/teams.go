// Package teams はチーム(ADR 0004 の段 3)。チーム = 仕事を受け付ける窓口(受付・指揮役・メンバー)と、
// そのチームの設定の上書き(モデル・上限・子の作成・送信・通知・役割)の束。
//
// 本文は人だけが書く設定 team:<名前>(config 表の行。tb team set)。1 行 1 つ、<キー> = <値>(# からはコメント):
//
//	intake  = project:web type:bug,task label:ui   受け付けるチケット(書いた条件をすべて満たすもの。値はカンマ区切りのどれか)
//	lead    = web-conductor                        受付のチケットを見て割り振る役(agent 名)
//	members = web-worker-* @worker                 メンバー(agent 名の glob か @役割)
//	model   = sonnet                               role-models の上書き
//	limits  = max_working_agents=3                 limits の上書き(このチームのメンバーだけ数える)
//	spawn   = allowed_roles=worker max_children_per_parent=3   spawn-policy の上書き
//	routes  = @worker -> team:web                  送信の規則の上書き(何行でも)
//	notify  = created type=bug priority>=high -> slack webui   通知の規則の上書き(何行でも)
//	roles   = worker=web-worker                    役割の置き換え(- なら役割の文面を渡さない)
//
// 決まり方は agent の個別の値 > チームの値 > 全体の設定 > 組み込みの既定。どれも書かなければ今と同じ。
// この package は本文を読む・形を確かめる・メンバーと受付を決めるだけで、上書きを効かせるのは各機能の側。
package teams

import (
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/config"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/util"
)

// Keys は本文に書けるキー(この順に表示する)。
var Keys = []string{"intake", "lead", "members", "model", "limits", "spawn", "routes", "notify", "roles"}

// multi は何行でも書けるキー(行ごとに 1 つの規則)。
var multi = []string{"routes", "notify"}

// LimitKeys はチームで上書きできる limits のキー(数えるのはチームのメンバーだけ)。
var LimitKeys = []string{"max_running_agents", "max_working_agents"}

// SpawnKeys はチームで上書きできる spawn-policy のキー。
// 子の数の全体の上限(max_children_total)は全体のまま(チームでは変えない)。
var SpawnKeys = []string{"allowed_roles", "max_children_per_parent", "max_depth", "model"}

var (
	// NameRE はチーム名(agent 名と同じ形)。
	NameRE    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	reAgent   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	reMember  = regexp.MustCompile(`^@?[A-Za-z0-9*?\[\]._+-]{1,64}$`)
	reModel   = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
	reRole    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	reProject = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	reLabel   = regexp.MustCompile(`^[^[:space:],"'<>;|&$` + "`" + `\\]{1,64}$`)
	reNum     = regexp.MustCompile(`^[0-9]{1,6}$`)
)

// Key は設定のキー(config 表の key)。
func Key(name string) string { return "team:" + name }

// Intake は受付の条件。空の欄は条件にしない。
type Intake struct {
	Projects, Types, Labels []string
}

// Empty は条件が 1 つも無いか。
func (in Intake) Empty() bool {
	return len(in.Projects) == 0 && len(in.Types) == 0 && len(in.Labels) == 0
}

// Match はチケットが受付の条件をすべて満たすか(ラベルはどれか 1 つを持っていればよい)。条件が無ければ当たらない。
func (in Intake) Match(project, typ string, labels []string) bool {
	if in.Empty() {
		return false
	}
	if len(in.Projects) > 0 && !slices.Contains(in.Projects, project) {
		return false
	}
	if len(in.Types) > 0 && !slices.Contains(in.Types, typ) {
		return false
	}
	if len(in.Labels) > 0 && !slices.ContainsFunc(labels, func(l string) bool { return slices.Contains(in.Labels, l) }) {
		return false
	}
	return true
}

// String は本文に書く形。
func (in Intake) String() string {
	var f []string
	for _, p := range [][2]any{{"project", in.Projects}, {"type", in.Types}, {"label", in.Labels}} {
		if v := p[1].([]string); len(v) > 0 {
			f = append(f, p[0].(string)+":"+strings.Join(v, ","))
		}
	}
	return strings.Join(f, " ")
}

// KV は <キー>=<値> の 1 つ(書いた順を保つ)。
type KV struct{ K, V string }

// Team は読んだ本文。
type Team struct {
	Name    string
	Src     string // db:<セッション> / db:*
	Intake  Intake
	Lead    string
	Members []string
	Model   string
	Limits  []KV
	Spawn   []KV
	Routes  []string
	Notify  []string
	// Roles は役割の置き換え(元の役割 → このチームで渡す役割)。RolesNone なら役割の文面を渡さない(roles = -)。
	Roles     []KV
	RolesNone bool
	// Set は本文に書いたキー。
	Set []string
}

// Has は本文にそのキーを書いたか。
func (t Team) Has(k string) bool { return slices.Contains(t.Set, k) }

// Limit はチームの limits の値(書いていなければ ok=false)。
func (t Team) Limit(k string) (string, bool) { return lookup(t.Limits, k) }

// SpawnValue はチームの spawn の値(書いていなければ ok=false)。
func (t Team) SpawnValue(k string) (string, bool) { return lookup(t.Spawn, k) }

// Role は役割 r の置き換え先(書いていなければ ok=false)。
func (t Team) Role(r string) (string, bool) { return lookup(t.Roles, r) }

func lookup(kvs []KV, k string) (string, bool) {
	for _, kv := range kvs {
		if kv.K == k {
			return kv.V, true
		}
	}
	return "", false
}

// Parse は本文を読む。errs は誤りの行(1 行ずつ「N 行目: …」)。誤りがあっても読めた行の値は入る。
// types はチケットの種別の一覧(intake の type: を確かめる。nil なら確かめない)。
func Parse(name, body string, types []string) (Team, string) {
	t := Team{Name: name}
	var bad strings.Builder
	for i, line := range config.Lines(body) {
		n := i + 1
		line = config.Trim(stripComment(line))
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			fmt.Fprintf(&bad, "%d 行目: <キー> = <値> の形にしてください: %s\n", n, line)
			continue
		}
		k, v = config.Trim(k), config.Trim(v)
		if !slices.Contains(Keys, k) {
			fmt.Fprintf(&bad, "%d 行目: 不明なキー %s(%s)\n", n, k, strings.Join(Keys, " "))
			continue
		}
		if t.Has(k) && !slices.Contains(multi, k) {
			fmt.Fprintf(&bad, "%d 行目: %s は 1 回だけ書けます\n", n, k)
			continue
		}
		if v == "" {
			fmt.Fprintf(&bad, "%d 行目: %s の値が空です\n", n, k)
			continue
		}
		if msg := t.apply(k, v, types); msg != "" {
			fmt.Fprintf(&bad, "%d 行目: %s\n", n, msg)
			continue
		}
		if !t.Has(k) {
			t.Set = append(t.Set, k)
		}
	}
	return t, bad.String()
}

// stripComment は行頭か空白のあとの # からを除く(値の中の # は残す。notify の規則と同じ)。
func stripComment(line string) string {
	if strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") {
		return ""
	}
	for i := 1; i < len(line); i++ {
		if line[i] == '#' && (line[i-1] == ' ' || line[i-1] == '\t') {
			return line[:i]
		}
	}
	return line
}

func fields(v string) []string { return strings.Fields(v) }

func list(v string) []string {
	var out []string
	for _, x := range strings.Split(v, ",") {
		if x = config.Trim(x); x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func (t *Team) apply(k, v string, types []string) string {
	switch k {
	case "intake":
		var in Intake
		for _, tok := range fields(v) {
			key, val, ok := strings.Cut(tok, ":")
			vals := list(val)
			if !ok || len(vals) == 0 {
				return "intake は project:<名前> type:<種別> label:<ラベル> の形(値はカンマ区切り): " + tok
			}
			switch key {
			case "project":
				for _, p := range vals {
					if !reProject.MatchString(p) {
						return "intake の project は英数字と _: " + p
					}
				}
				in.Projects = append(in.Projects, vals...)
			case "type":
				for _, ty := range vals {
					if types != nil && !slices.Contains(types, ty) {
						return "intake の type は " + strings.Join(types, " ") + " のどれか: " + ty
					}
				}
				in.Types = append(in.Types, vals...)
			case "label":
				for _, l := range vals {
					if !reLabel.MatchString(l) {
						return "intake の label に使えない文字があります: " + l
					}
				}
				in.Labels = append(in.Labels, vals...)
			default:
				return "intake に書けるのは project: type: label: だけ: " + tok
			}
		}
		t.Intake = in
	case "lead":
		if !reAgent.MatchString(v) {
			return "lead は agent 名 1 つ: " + v
		}
		t.Lead = v
	case "members":
		for _, m := range fields(v) {
			if strings.HasPrefix(m, "team:") || !reMember.MatchString(m) {
				return "members は agent 名の glob か @役割: " + m
			}
			if !slices.Contains(t.Members, m) {
				t.Members = append(t.Members, m)
			}
		}
	case "model":
		if !reModel.MatchString(v) {
			return "model に使えない文字があります: " + v
		}
		t.Model = v
	case "limits", "spawn":
		allowed := LimitKeys
		if k == "spawn" {
			allowed = SpawnKeys
		}
		var kvs []KV
		for _, tok := range fields(v) {
			kk, vv, ok := strings.Cut(tok, "=")
			if !ok || !slices.Contains(allowed, kk) {
				return k + " に書けるのは " + strings.Join(allowed, " ") + " の <キー>=<値>: " + tok
			}
			if msg := checkValue(k, kk, vv); msg != "" {
				return msg
			}
			kvs = append(kvs, KV{kk, vv})
		}
		if k == "limits" {
			t.Limits = kvs
		} else {
			t.Spawn = kvs
		}
	case "routes":
		l, r, ok := strings.Cut(strings.TrimPrefix(v, "!"), "->")
		if !ok || config.Trim(l) == "" || config.Trim(r) == "" {
			return "routes は <送り手> -> <宛先> [: <種別>=now|hold|block ...] の形: " + v
		}
		t.Routes = append(t.Routes, v)
	case "notify":
		if !strings.Contains(v, "->") {
			return "notify は <イベントの種類> [条件 ...] -> <届け先 ...> の形: " + v
		}
		t.Notify = append(t.Notify, v)
	case "roles":
		if v == "-" {
			t.RolesNone = true
			return ""
		}
		for _, tok := range fields(v) {
			from, to, ok := strings.Cut(tok, "=")
			if !ok || !reRole.MatchString(from) || (to != "-" && !reRole.MatchString(to)) {
				return "roles は - か <役割>=<このチームで渡す役割>(- なら渡さない): " + tok
			}
			t.Roles = append(t.Roles, KV{from, to})
		}
	}
	return ""
}

func checkValue(sect, k, v string) string {
	switch k {
	case "allowed_roles":
		for _, r := range list(v) {
			if r != "-" && !reRole.MatchString(r) {
				return sect + " の allowed_roles は役割名のカンマ区切りか -: " + v
			}
		}
	case "model":
		if !reModel.MatchString(v) {
			return sect + " の model に使えない文字があります: " + v
		}
	default:
		if v != "unlimited" && !reNum.MatchString(v) {
			return sect + " の " + k + " は 0 以上の整数か unlimited: " + v
		}
		if k == "max_running_agents" && v == "0" {
			return sect + " の max_running_agents は 1 以上の整数か unlimited: " + v
		}
	}
	return ""
}

// Load は設定 team:<名前> を読む(このセッションの行 > 共通の行)。無ければ ok=false。誤りのある行は飛ばす。
func Load(db *sql.DB, session, name string) (Team, bool) {
	if !NameRE.MatchString(name) {
		return Team{}, false
	}
	body, shared, ok := config.DBRow(db, session, Key(name))
	if !ok {
		return Team{}, false
	}
	t, _ := Parse(name, body, nil)
	t.Src = "db:" + session
	if shared {
		t.Src = "db:*"
	}
	return t, true
}

// Names はチーム名の一覧(このセッションと共通の行。名前の順で重複なし)。
func Names(db *sql.DB, session string) []string {
	var out []string
	rows, err := db.Query(`SELECT DISTINCT substr(key, 6) FROM main.config WHERE key LIKE 'team:%' AND herdr_session IN (?, '*')`, session)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil && NameRE.MatchString(n) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// All はすべてのチーム(名前の順)。
func All(db *sql.DB, session string) []Team {
	var out []Team
	for _, n := range Names(db, session) {
		if t, ok := Load(db, session, n); ok {
			out = append(out, t)
		}
	}
	return out
}

// ForTicket は受付の条件に当たる最初のチーム(名前の順)。当たらなければ空。
func ForTicket(all []Team, project, typ string, labels []string) string {
	for _, t := range all {
		if t.Intake.Match(project, typ, labels) {
			return t.Name
		}
	}
	return ""
}

// Registered は台帳(agents.team)に書いたチーム(無ければ空)。
func Registered(db *sql.DB, agent string) string {
	var t sql.NullString
	_ = db.QueryRow(`SELECT team FROM agents WHERE name=?`, agent).Scan(&t)
	return t.String
}

// Matcher は agent 名をパターン(glob か @役割)と比べる: 0 一致 / 1 不一致 / 2 確かめられない(agents.Roles.Match)。
// nil なら @役割 のパターンは当たらない(名前の glob だけで決める)。
type Matcher func(name, pat string) int

// Of は agent のチーム: 台帳の team > members に当たる最初のチーム(名前の順)。src は ledger / members:<パターン> / 空。
// 台帳の team に書いたチームの設定が無くても、台帳の値を返す(設定を消したあとも、どのチームだったかは残す)。
func Of(db *sql.DB, session, agent string, match Matcher) (team, src string) {
	if t := Registered(db, agent); t != "" {
		return t, "ledger"
	}
	return OfAmong(All(db, session), "", agent, match)
}

// OfAmong は Of と同じ決まり方を、読んであるチーム all(名前の順)と台帳の値 ledger で決める
// (多くの agent を続けて決めるとき、チームの設定を 1 回だけ読むため)。
func OfAmong(all []Team, ledger, agent string, match Matcher) (team, src string) {
	if ledger != "" {
		return ledger, "ledger"
	}
	for _, t := range all {
		if p, ok := t.MemberPattern(agent, match); ok {
			return t.Name, "members:" + p
		}
	}
	return "", ""
}

// MemberPattern は agent が当たる members のパターン(当たらなければ ok=false)。
func (t Team) MemberPattern(agent string, match Matcher) (string, bool) {
	for _, p := range t.Members {
		if strings.HasPrefix(p, "@") {
			if match != nil && match(agent, p) == 0 {
				return p, true
			}
			continue
		}
		if util.Glob(p, agent) {
			return p, true
		}
	}
	return "", false
}
