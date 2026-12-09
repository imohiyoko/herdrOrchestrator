package webui

import (
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// dashopts.go はダッシュボードの「期間」と「光らせるもの」の切り替え。
// 選んだものは URL(?days=&hl=&who=)に載せ、同じ値をクッキーにも残す。次に /dashboard を
// クエリなしで開いたとき(ナビから・ボタンで動かした後に戻ったとき)はクッキーの値で描く。
// 切り替えはただのリンクなので、スクリプトが無くても動き、自動更新も止めない。

const (
	dashCookie   = "herdr_dash"
	dashStaleDay = 3   // 「動きのない」: 閉じていないまま、この日数より長く更新が無い
	dashWhoMax   = 100 // 担当の名前の長さの上限
)

// dashPeriods は選べる期間(日)。既定は dashDays。
var dashPeriods = []int{7, 14, 30, 90}

// dashKinds は光らせるものの種類(画面に出す順)。color は光の色。
var dashKinds = []struct{ key, label, color string }{
	{"blocked", "止まっている", colBlock},
	{"review", "レビュー待ち", colActive},
	{"stale", "動きのない(" + strconv.Itoa(dashStaleDay) + " 日以上)", "#bf8700"},
	{"new", "今日できた", "#8250df"},
	{"done", "今日の完了", colDone},
}

// dashDefaultHL は何も選んでいないときに光らせるもの。
var dashDefaultHL = []string{"blocked"}

type dashOpts struct {
	days   int
	hl     map[string]bool
	who    string          // この担当のチケット・動きも光らせる(空なら無し)
	hide   map[string]bool // 累積フロー図で隠す帯(cfdBands の key)
	sprint string          // このスプリント(S-<n>)のチケットだけを見る(空ならすべて)
	ids    map[string]bool // sprint のチケットの id(描くときに埋める。nil なら絞らない)
}

// keep は、このチケットを数えるか(スプリントで絞っていなければすべて)。
func (o dashOpts) keep(id string) bool { return o.ids == nil || o.ids[id] }

// cfdBands は累積フロー図の帯(下から積む順)。?hide= で個別に隠せる。
var cfdBands = []struct{ key, label, color string }{
	{"done", "完了", colDone},
	{"started", "着手済み", colActive},
	{"todo", "未着手", colTodo},
}

func isCfdBand(k string) bool {
	for _, x := range cfdBands {
		if x.key == k {
			return true
		}
	}
	return false
}

func isDashKind(k string) bool {
	for _, x := range dashKinds {
		if x.key == k {
			return true
		}
	}
	return false
}

// parseDashOpts は ?days=&hl=&who=&hide= を読む。知らない値は捨てて既定に戻す。
// explicit は、クエリで期間か光らせるものを指定したか(クッキーに残すかどうか)。
func parseDashOpts(qs map[string][]string) (o dashOpts, explicit bool) {
	o = dashOpts{days: dashDays, hl: map[string]bool{}, hide: map[string]bool{}}
	_, hasDays := qs["days"]
	_, hasHL := qs["hl"]
	_, hasWho := qs["who"]
	_, hasHide := qs["hide"]
	_, hasSprint := qs["sprint"]
	explicit = hasDays || hasHL || hasWho || hasHide || hasSprint
	if v := qs["sprint"]; len(v) > 0 && reSprint.MatchString(strings.TrimSpace(v[0])) {
		o.sprint = strings.TrimSpace(v[0])
	}
	for _, x := range qs["hide"] {
		for _, k := range strings.Split(x, ",") {
			if k = strings.TrimSpace(k); isCfdBand(k) {
				o.hide[k] = true
			}
		}
	}
	if len(o.hide) == len(cfdBands) { // 全部は隠さない
		o.hide = map[string]bool{}
	}
	if v := qs["days"]; len(v) > 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(v[0])); err == nil {
			for _, p := range dashPeriods {
				if p == n {
					o.days = n
				}
			}
		}
	}
	if hasHL {
		for _, x := range qs["hl"] {
			for _, k := range strings.Split(x, ",") {
				if k = strings.TrimSpace(k); isDashKind(k) {
					o.hl[k] = true
				}
			}
		}
	} else {
		for _, k := range dashDefaultHL {
			o.hl[k] = true
		}
	}
	if v := qs["who"]; len(v) > 0 {
		o.who = runesN(strings.TrimFunc(v[0], pyIsSpace), dashWhoMax)
	}
	return o, explicit
}

// query は、この設定を表すクエリ(hl が空なら hl=none。クエリなしと区別するため)。
func (o dashOpts) query() string {
	vs := url.Values{}
	vs.Set("days", strconv.Itoa(o.days))
	var ks []string
	for _, k := range dashKinds {
		if o.hl[k.key] {
			ks = append(ks, k.key)
		}
	}
	if len(ks) == 0 {
		ks = []string{"none"}
	}
	vs.Set("hl", strings.Join(ks, ","))
	if o.who != "" {
		vs.Set("who", o.who)
	}
	if o.sprint != "" {
		vs.Set("sprint", o.sprint)
	}
	var hs []string
	for _, b := range cfdBands {
		if o.hide[b.key] {
			hs = append(hs, b.key)
		}
	}
	if len(hs) > 0 {
		vs.Set("hide", strings.Join(hs, ","))
	}
	return vs.Encode()
}

func (o dashOpts) href() string { return "/dashboard?" + o.query() }

func (o dashOpts) clone() dashOpts {
	n := dashOpts{days: o.days, who: o.who, sprint: o.sprint, hl: map[string]bool{}, hide: map[string]bool{}}
	for k, v := range o.hl {
		n.hl[k] = v
	}
	for k, v := range o.hide {
		n.hide[k] = v
	}
	return n
}

// dashOptsOf は、このリクエストの設定。クエリで指定していればそれをクッキーにも残し、
// していなければクッキーの値(無ければ既定)を使う。
func dashOptsOf(q *rq, c pageCtx) dashOpts {
	o, explicit := parseDashOpts(c.qs)
	if explicit {
		if q != nil && q.w != nil {
			q.w.Header().Add("Set-Cookie", dashCookie+"="+url.QueryEscape(o.query())+"; Path=/; SameSite=Strict; Max-Age=31536000")
		}
		return o
	}
	if q != nil && q.r != nil {
		if ck, err := q.r.Cookie(dashCookie); err == nil {
			if raw, err := url.QueryUnescape(ck.Value); err == nil {
				if vs, err := url.ParseQuery(raw); err == nil {
					o, _ = parseDashOpts(vs)
				}
			}
		}
	}
	return o
}

// glowTask は 1 枚のチケットを光らせる種類(光らせないなら "")。now は今(UTC)。
func (o dashOpts) glowTask(cat, owner string, created, updated time.Time, open bool, now time.Time) string {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	switch {
	case open && o.hl["blocked"] && cat == "blocked":
		return "blocked"
	case open && o.hl["review"] && cat == "review":
		return "review"
	case open && o.hl["stale"] && isStale(updated, now):
		return "stale"
	case o.hl["new"] && !created.IsZero() && !created.Before(today):
		return "new"
	case o.who != "" && owner == o.who:
		return "who"
	}
	return ""
}

func isStale(updated, now time.Time) bool {
	return !updated.IsZero() && now.Sub(updated) >= time.Duration(dashStaleDay)*24*time.Hour
}

// glowCls は光らせる種類の class(空なら "")。
func glowCls(kind string) string {
	if kind == "" {
		return ""
	}
	return " glow g-" + kind
}

// dashSprint はスプリントの選択肢(S-<n> と見出し)。
type dashSprint struct{ id, label string }

// dashControls は期間・スプリント・光らせるものの切り替え(リンクの並び)。counts は種類ごとの今の件数、owners は担当の候補。
func dashControls(o dashOpts, counts map[string]int, owners []string, sprints []dashSprint) string {
	var b strings.Builder
	b.WriteString(`<div class=dctl>`)
	if len(sprints) > 0 {
		b.WriteString(`<div class=chips><span class=flabel>スプリント</span>`)
		all := o.clone()
		all.sprint = ""
		if o.sprint == "" {
			b.WriteString(`<a class="dchip on" aria-current="true" href="` + E(all.href()) + `">すべて</a>`)
		} else {
			b.WriteString(`<a class=dchip href="` + E(all.href()) + `">すべて</a>`)
		}
		for _, sp := range sprints {
			n := o.clone()
			n.sprint = sp.id
			cur := ""
			if sp.id == o.sprint {
				cur = ` on" aria-current="true`
			}
			b.WriteString(`<a class="dchip` + cur + `" href="` + E(n.href()) + `">` + E(sp.label) + `</a>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`<div class=chips><span class=flabel>期間</span>`)
	for _, p := range dashPeriods {
		n := o.clone()
		n.days = p
		cur := ""
		if p == o.days {
			cur = ` on" aria-current="true`
		}
		b.WriteString(`<a class="dchip` + cur + `" href="` + E(n.href()) + `">` + strconv.Itoa(p) + ` 日</a>`)
	}
	b.WriteString(`</div><div class=chips><span class=flabel>光らせる</span>`)
	for _, k := range dashKinds {
		n := o.clone()
		n.hl[k.key] = !o.hl[k.key]
		cur := ""
		if o.hl[k.key] {
			cur = ` on" aria-pressed="true`
		}
		b.WriteString(`<a class="dchip g-` + k.key + cur + `" href="` + E(n.href()) + `"><span class=dot></span>` + E(k.label) +
			` <span class=note>` + strconv.Itoa(counts[k.key]) + `</span></a>`)
	}
	if len(owners) > 0 || o.who != "" {
		b.WriteString(`</div><div class=chips><span class=flabel>担当</span>`)
		if o.who != "" && !contains(owners, o.who) {
			owners = append([]string{o.who}, owners...)
		}
		for _, w := range owners {
			n := o.clone()
			cur := ""
			if w == o.who {
				n.who = ""
				cur = ` on" aria-pressed="true`
			} else {
				n.who = w
			}
			b.WriteString(`<a class="dchip g-who` + cur + `" href="` + E(n.href()) + `"><span class=dot></span>👤 ` + E(w) + `</a>`)
		}
	}
	reset := dashOpts{days: dashDays, hl: map[string]bool{}}
	for _, k := range dashDefaultHL {
		reset.hl[k] = true
	}
	b.WriteString(`</div><p class=note>選んだものは光って見えます(この設定はブラウザに残ります)。<a href="` + E(reset.href()) + `">元に戻す</a></p></div>`)
	return b.String()
}

// sortedOwners は担当の名前を、閉じていないチケットの多い順に並べたもの。
func sortedOwners(open map[string]int) []string {
	var ws []string
	for w := range open {
		ws = append(ws, w)
	}
	sort.Slice(ws, func(i, j int) bool {
		if open[ws[i]] != open[ws[j]] {
			return open[ws[i]] > open[ws[j]]
		}
		return ws[i] < ws[j]
	})
	return ws
}

// cfdToggles は累積フロー図の帯を出す・隠す切り替え(最後の 1 つは隠せない)。
func cfdToggles(o dashOpts) string {
	shown := 0
	for _, b := range cfdBands {
		if !o.hide[b.key] {
			shown++
		}
	}
	var s strings.Builder
	s.WriteString(`<div class="chips cfdtg"><span class=flabel>表示する帯</span>`)
	for i := len(cfdBands) - 1; i >= 0; i-- { // 図の上から順
		b := cfdBands[i]
		on := !o.hide[b.key]
		dot := `<span class=dot style="background:` + b.color + `"></span>`
		if on && shown == 1 {
			s.WriteString(`<span class="dchip on" aria-pressed="true" title="最後の帯は隠せません">` + dot + b.label + `</span>`)
			continue
		}
		n := o.clone()
		n.hide[b.key] = on
		cur := ""
		if on {
			cur = ` on" aria-pressed="true`
		}
		s.WriteString(`<a class="dchip` + cur + `" href="` + E(n.href()) + `">` + dot + b.label + `</a>`)
	}
	s.WriteString(`</div>`)
	return s.String()
}
