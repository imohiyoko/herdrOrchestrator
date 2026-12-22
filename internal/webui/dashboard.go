package webui

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	appticket "github.com/imohiyoko/herdrorchestrator/internal/app/ticket"
)

// dashboard.go はダッシュボード(/dashboard)。人が眺めて楽しい画面。
// 中心はチケットの累積フロー図(作ったチケットが積み上がり、着手・完了がその後を追う)。
// 数と流れだけを見せる。チケットのカードと状態の移動はボード(/board。boardcards.go)が持つ(同じカードを 2 画面に出さない)。
// 図は SVG をサーバーで描く(スクリプトなし。日ごとの値は各日の <title> と下の表で読める)。

const (
	dashDays    = 30  // 期間(累積フロー図の日数と「直近」の日数。今日を含む。日付は UTC)の既定。?days= で切り替える
	dashEvents  = 15  // 最近の動きの件数
	dashLeaders = 8   // 担当の数
	dashOpenMax = 200 // スプリントで絞るときに読む「最近の動き」の件数
)

// 色(dataviz の既定の分類色の 1〜3 番。隣り合う組の色覚の差を確かめたもの)。文字は色にせず、印だけを色にする。
const (
	colTodo   = "#f47230" // 未着手
	colActive = "#257de0" // 進行中
	colDone   = "#00b894" // 完了
	colBlock  = "#cf222e" // blocked(状態の色。文字と一緒に出す)
)

// flowTask は 1 枚のチケットの、作った・着手・閉じた時刻(着手・閉じたが無ければゼロ)。
type flowTask struct {
	id, status, owner        string
	created, started, closed time.Time
	updated                  time.Time
	hasStarted, hasClosed    bool
}

func (v *sv) flowTasks() []flowTask {
	st := v.statuses()
	var out []flowTask
	for _, r := range appticket.FlowRows(v.qChecked, v.sess) {
		c, ok := parseTS(r["created_at"])
		if !ok {
			continue
		}
		upd, ok := parseTS(r["updated_at"])
		if !ok || upd.Before(c) {
			upd = c
		}
		t := flowTask{id: pyStr(r["id"]), status: pyStr(r["status"]), owner: pyStr(r["owner_agent"]), created: c, updated: upd}
		if r["owner_agent"] == nil {
			t.owner = ""
		}
		cat := st.cat[t.status]
		if cat == "done" || cat == "cancelled" {
			t.hasClosed = true
			t.closed = upd
			if x, ok := parseTS(r["closed_at"]); ok {
				t.closed = x
			}
			if t.closed.Before(c) {
				t.closed = c
			}
		}
		if cat != "todo" {
			t.hasStarted = true
			t.started = upd
			if t.hasClosed {
				t.started = t.closed
			}
			if x, ok := parseTS(r["started_at"]); ok {
				t.started = x
			}
			if t.started.Before(c) {
				t.started = c
			}
			if t.hasClosed && t.started.After(t.closed) {
				t.started = t.closed
			}
		}
		out = append(out, t)
	}
	return out
}

// flowPoint は 1 日の終わり(UTC)の累計。
type flowPoint struct {
	day                      time.Time
	created, started, closed int
}

func flowSeries(tasks []flowTask, today time.Time, days int) []flowPoint {
	pts := make([]flowPoint, days)
	for i := range pts {
		day := today.AddDate(0, 0, i-days+1)
		end := day.AddDate(0, 0, 1)
		p := flowPoint{day: day}
		for _, t := range tasks {
			if t.created.Before(end) {
				p.created++
			}
			if t.hasStarted && t.started.Before(end) {
				p.started++
			}
			if t.hasClosed && t.closed.Before(end) {
				p.closed++
			}
		}
		pts[i] = p
	}
	return pts
}

// niceMax は目盛りの上端(4 本の目盛りの間隔を、上の桁だけの整数に切り上げる。5 → 8、23 → 24、41 → 80)。
func niceMax(n int) int {
	if n <= 4 {
		return 4
	}
	x := float64(n) / 4
	m := math.Pow(10, math.Floor(math.Log10(x)))
	return 4 * int(math.Ceil(x/m)*m)
}

// flowSVG は累積フロー図(下から完了・進行中・未着手の帯を積む)。hide の帯は除いて積み直し、目盛りもそれに合わせる。
func flowSVG(pts []flowPoint, hide map[string]bool) string {
	const w, h, l, r, t, b = 760.0, 260.0, 40.0, 92.0, 12.0, 26.0
	pw, ph := w-l-r, h-t-b
	val := map[string]func(flowPoint) int{
		"done":    func(p flowPoint) int { return p.closed },
		"started": func(p flowPoint) int { return p.started - p.closed },
		"todo":    func(p flowPoint) int { return p.created - p.started },
	}
	type vband struct {
		label, color string
		v            func(flowPoint) int
	}
	var vis []vband
	for _, cb := range cfdBands {
		if !hide[cb.key] {
			vis = append(vis, vband{cb.label, cb.color, val[cb.key]})
		}
	}
	if len(vis) == 0 {
		for _, cb := range cfdBands {
			vis = append(vis, vband{cb.label, cb.color, val[cb.key]})
		}
	}
	all := len(vis) == len(cfdBands)
	// below(k, p) は k 番目の帯の下端(それより下の見えている帯の合計)
	below := func(k int, p flowPoint) int {
		n := 0
		for j := 0; j < k; j++ {
			n += vis[j].v(p)
		}
		return n
	}
	total := func(p flowPoint) int { return below(len(vis), p) }
	top := 0
	for _, p := range pts {
		top = max(top, total(p))
	}
	ymax := niceMax(top)
	x := func(i int) float64 {
		if len(pts) == 1 {
			return l + pw
		}
		return l + pw*float64(i)/float64(len(pts)-1)
	}
	y := func(n int) float64 { return t + ph - ph*float64(n)/float64(ymax) }
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }
	band := func(lo, hi func(flowPoint) int, color string) string {
		var s strings.Builder
		for i, p := range pts {
			s.WriteString(f(x(i)) + "," + f(y(hi(p))) + " ")
		}
		for i := len(pts) - 1; i >= 0; i-- {
			s.WriteString(f(x(i)) + "," + f(y(lo(pts[i]))) + " ")
		}
		return `<polygon points="` + strings.TrimSpace(s.String()) + `" fill="` + color + `" fill-opacity=".85" stroke="#fff" stroke-width="2" stroke-linejoin="round"/>`
	}
	var g strings.Builder
	fmt.Fprintf(&g, `<svg class=cfd viewBox="0 0 %d %d" role=img aria-labelledby=cfdt><title id=cfdt>チケットの累積フロー(直近 %d 日)</title>`, int(w), int(h), len(pts))
	for i := 0; i <= 4; i++ {
		n := ymax * i / 4
		fmt.Fprintf(&g, `<line x1="%s" x2="%s" y1="%s" y2="%s" stroke="#d0d7de" stroke-width="1"/>`, f(l), f(l+pw), f(y(n)), f(y(n)))
		fmt.Fprintf(&g, `<text x="%s" y="%s" text-anchor=end class=ax>%d</text>`, f(l-6), f(y(n)+4), n)
	}
	for k, vb := range vis {
		k := k
		g.WriteString(band(func(p flowPoint) int { return below(k, p) }, func(p flowPoint) int { return below(k+1, p) }, vb.color))
	}
	if all { // 上の線は作ったチケットの累計(全部の帯を出しているときだけ)
		var line strings.Builder
		for i, p := range pts {
			line.WriteString(f(x(i)) + "," + f(y(p.created)) + " ")
		}
		g.WriteString(`<polyline points="` + strings.TrimSpace(line.String()) + `" fill="none" stroke="#1f2328" stroke-width="2" stroke-linejoin="round"/>`)
	}
	tick := 7
	switch {
	case len(pts) <= 7:
		tick = 1
	case len(pts) <= 14:
		tick = 2
	case len(pts) > 45:
		tick = 14
	}
	for i, p := range pts {
		if i%tick == (len(pts)-1)%tick {
			fmt.Fprintf(&g, `<text x="%s" y="%s" text-anchor=middle class=ax>%s</text>`, f(x(i)), f(h-8), p.day.Format("01-02"))
		}
	}
	// 右端の直接ラベル(帯の真ん中。重なるときは下へずらす)
	last := pts[len(pts)-1]
	prev := -1e9
	for k := len(vis) - 1; k >= 0; k-- { // 上の帯から
		mid := (y(below(k, last)) + y(below(k+1, last))) / 2
		yy := math.Max(mid+4, prev+15)
		prev = yy
		fmt.Fprintf(&g, `<rect x="%s" y="%s" width="8" height="8" rx="2" fill="%s"/><text x="%s" y="%s" class=lb>%s %d</text>`,
			f(l+pw+8), f(yy-8), vis[k].color, f(l+pw+20), f(yy), vis[k].label, vis[k].v(last))
	}
	// 今の点(ゆっくり脈打つ)
	fmt.Fprintf(&g, `<circle class=now cx="%s" cy="%s" r="4" fill="#1f2328" stroke="#fff" stroke-width="2"/>`, f(x(len(pts)-1)), f(y(total(last))))
	// 日ごとの当たり判定(マウスを載せると、その日の値が出る)
	step := pw
	if len(pts) > 1 {
		step = pw / float64(len(pts)-1)
	}
	for i, p := range pts {
		fmt.Fprintf(&g, `<rect class=hit x="%s" y="%s" width="%s" height="%s"><title>%s 作成 %d / 着手 %d / 完了 %d(未着手 %d・着手済み %d)</title></rect>`,
			f(x(i)-step/2), f(t), f(step), f(ph), p.day.Format("2006-01-02"), p.created, p.started, p.closed, p.created-p.started, p.started-p.closed)
	}
	g.WriteString(`</svg>`)
	return g.String()
}

func dashTile(label, value, sub, cls string) string {
	cls = strings.TrimSpace(cls)
	if sub != "" {
		sub = `<span class=tsub>` + sub + `</span>`
	}
	return `<div class="tile ` + cls + `"><span class=tlabel>` + label + `</span><span class=tval>` + value + `</span>` + sub + `</div>`
}

func signed(n int) string {
	if n > 0 {
		return "+" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

func (s *Server) pageDashboard(q *rq, c pageCtx) (string, string) {
	v := q.data()
	st := v.statuses()
	o := dashOptsOf(q, c)
	sprints := v.dashSprints(&o)
	var tasks []flowTask
	for _, t := range v.flowTasks() {
		if o.keep(t.id) {
			tasks = append(tasks, t)
		}
	}
	now := nowFn().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	tomorrow := today.AddDate(0, 0, 1)
	weekAgo := tomorrow.AddDate(0, 0, -o.days)
	twoWeeksAgo := weekAgo.AddDate(0, 0, -o.days)
	var open, active, blocked, newToday, doneToday, doneWeek, donePrev int
	counts := map[string]int{}
	ownerOpen := map[string]int{}
	byStatus := map[string]int{}
	type lead struct {
		name       string
		done, open int
	}
	leads := map[string]*lead{}
	leadOf := func(n string) *lead {
		if leads[n] == nil {
			leads[n] = &lead{name: n}
		}
		return leads[n]
	}
	for _, t := range tasks {
		byStatus[t.status]++
		cat := st.cat[t.status]
		if !t.hasClosed {
			open++
			if t.owner != "" {
				leadOf(t.owner).open++
				ownerOpen[t.owner]++
			}
			if cat == "review" {
				counts["review"]++
			}
		}
		switch cat {
		case "active", "review":
			active++
		case "blocked":
			blocked++
			if !t.hasClosed {
				counts["blocked"]++
			}
		}
		if !t.created.Before(today) && t.created.Before(tomorrow) {
			newToday++
			counts["new"]++
		}
		if t.hasClosed {
			if !t.closed.Before(today) && t.closed.Before(tomorrow) {
				doneToday++
				counts["done"]++
			}
			if !t.closed.Before(weekAgo) && t.closed.Before(tomorrow) {
				doneWeek++
				if t.owner != "" {
					leadOf(t.owner).done++
				}
			} else if !t.closed.Before(twoWeeksAgo) && t.closed.Before(weekAgo) {
				donePrev++
			}
		}
	}
	var body strings.Builder
	body.WriteString(doneNotice(c) + editErr(c))
	body.WriteString(dashControls(o, counts, sortedOwners(ownerOpen), sprints))
	board := "/board"
	if o.sprint != "" {
		board += "?sprint=" + pyQuote(o.sprint, "")
	}
	body.WriteString(`<p class=note>日付は UTC。ここは数と流れを見る画面です。チケットのカードを見る・動かすのは <a href="` + E(board) + `">ボード</a>、` +
		`条件で探すのは <a href="/tasks">タスク</a> から。</p>`)
	if len(tasks) == 0 && o.sprint != "" {
		body.WriteString(`<p class=note>スプリント ` + E(o.sprint) + ` にはまだチケットがありません。<code>tb update &lt;id&gt; --sprint ` + E(o.sprint) + `</code> で入れられます。</p>`)
		return "ダッシュボード", body.String()
	}
	if len(tasks) == 0 {
		body.WriteString(`<p class=note>まだチケットがありません。<code>tb add</code> で作ると、ここに積み上がっていきます。</p>`)
		return "ダッシュボード", body.String()
	}
	blk := ""
	if blocked > 0 {
		blk = "warnt"
	}
	if o.hl["blocked"] && counts["blocked"] > 0 {
		blk += glowCls("blocked")
	}
	actCls, todayCls := "", ""
	if o.hl["review"] && counts["review"] > 0 {
		actCls = glowCls("review")
	}
	if o.hl["new"] && newToday > 0 {
		todayCls = glowCls("new")
	} else if o.hl["done"] && doneToday > 0 {
		todayCls = glowCls("done")
	}
	ds := strconv.Itoa(o.days)
	body.WriteString(`<div class=tiles>` +
		dashTile("未完了", strconv.Itoa(open), "", "") +
		dashTile("進行中", strconv.Itoa(active), "active と review", actCls) +
		dashTile("止まっている", strconv.Itoa(blocked), "blocked", blk) +
		dashTile("今日", `<span class=up>+`+strconv.Itoa(newToday)+`</span> <span class=dn>✓`+strconv.Itoa(doneToday)+`</span>`, "作成 / 完了", todayCls) +
		dashTile("直近 "+ds+" 日の完了", strconv.Itoa(doneWeek), "その前の "+ds+" 日から "+signed(doneWeek-donePrev), "") +
		`</div>`)

	pts := flowSeries(tasks, today, o.days)
	body.WriteString(fmt.Sprintf(`<h2>累積フロー(直近 %d 日)</h2>`, o.days))
	cfdNote := `<p class=note>上の線が作ったチケットの累計。下から完了・着手済み(blocked を含む)・未着手の帯が積み重なり、完了の帯が上の線に追いつくほど片づいています。`
	if len(o.hide) > 0 {
		cfdNote = `<p class=note>隠した帯を除いて積み直しています(目盛りも見えている帯に合わせます)。`
	}
	body.WriteString(`<div class=panel>` + cfdToggles(o) + flowSVG(pts, o.hide) + cfdNote +
		`着手と完了の時刻はチケットの履歴から(履歴の無い古いチケットは最後の更新の時刻)。</p></div>`)

	// 状態ごとの件数(設定した順。閉じた状態は最後にまとめる)
	var names []string
	seen := map[string]bool{}
	for _, r := range st.rows {
		if !seen[r.name] {
			seen[r.name] = true
			names = append(names, r.name)
		}
	}
	var extra []string
	for k := range byStatus {
		if !seen[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	names = append(names, extra...)
	most := 1
	for _, n := range byStatus {
		most = max(most, n)
	}
	body.WriteString(`<div class=cols><div class=panel><h2>状態ごとのチケット</h2><div class=bars>`)
	for _, k := range names {
		n := byStatus[k]
		if n == 0 {
			continue
		}
		color, cat := colTodo, st.cat[k]
		switch cat {
		case "active", "review":
			color = colActive
		case "blocked":
			color = colBlock
		case "done", "cancelled":
			color = colDone
		}
		bcls := ""
		if (cat == "blocked" || cat == "review") && o.hl[cat] {
			bcls = glowCls(cat)
		}
		catNote := ""
		if cat != k && cat != "" {
			catNote = ` <span class=note>` + E(cat) + `</span>`
		}
		fmt.Fprintf(&body, `<a class="bar%s" href="/tasks?status=%s&amp;view=all"><span class=bname>%s%s</span>`+
			`<span class=btrack><span class=bfill style="width:%.1f%%;background:%s"></span></span><span class=bnum>%d</span></a>`,
			bcls, pyQuote(k, ""), E(k), catNote, 100*float64(n)/float64(most), color, n)
	}
	body.WriteString(`</div></div>`)

	// 担当ごと(直近 7 日に閉じた数の多い順)
	var ls []*lead
	for _, x := range leads {
		ls = append(ls, x)
	}
	sort.Slice(ls, func(i, j int) bool {
		if ls[i].done != ls[j].done {
			return ls[i].done > ls[j].done
		}
		if ls[i].open != ls[j].open {
			return ls[i].open > ls[j].open
		}
		return ls[i].name < ls[j].name
	})
	if len(ls) > dashLeaders {
		// 選んだ担当は、上位に入っていなくても最後の枠に残す
		for i := dashLeaders; i < len(ls); i++ {
			if o.who != "" && ls[i].name == o.who {
				ls[dashLeaders-1] = ls[i]
				break
			}
		}
		ls = ls[:dashLeaders]
	}
	body.WriteString(`<div class=panel><h2>担当ごと(直近 ` + ds + ` 日)</h2>`)
	if len(ls) == 0 {
		body.WriteString(`<p class=note>(担当のついたチケットなし)</p>`)
	} else {
		top := 1
		for _, x := range ls {
			top = max(top, x.done)
		}
		body.WriteString(`<div class=bars>`)
		for _, x := range ls {
			wcls := ""
			if o.who != "" && x.name == o.who {
				wcls = glowCls("who")
			}
			fmt.Fprintf(&body, `<a class="bar%s" href="/tasks?owner=%s&amp;view=all"><span class=bname>%s</span>`+
				`<span class=btrack><span class=bfill style="width:%.1f%%;background:%s"></span></span><span class=bnum>✓%d <span class=note>残り %d</span></span></a>`,
				wcls, pyQuote(x.name, ""), E(x.name), 100*float64(x.done)/float64(top), colDone, x.done, x.open)
		}
		body.WriteString(`</div>`)
	}
	body.WriteString(`</div></div>`)

	// 最近の動き
	var rows [][]string
	nev := dashEvents
	if o.ids != nil {
		nev = dashOpenMax // スプリントで絞るときは多めに読んで、そのチケットの動きだけを dashEvents 件まで
	}
	for _, e := range appticket.RecentEvents(v.qChecked, v.sess, nev) {
		if !o.keep(pyStr(e["task_id"])) {
			continue
		}
		if len(rows) == dashEvents {
			break
		}
		what, glow := "", ""
		at, _ := parseTS(e["created_at"])
		isToday := !at.IsZero() && !at.Before(today)
		switch pyStr(e["kind"]) {
		case "created":
			what = "🆕 作成(" + ev(e["new"]) + ")"
			if o.hl["new"] && isToday {
				glow = "new"
			}
		case "status":
			icon := "➡️"
			switch st.cat[pyStr(e["new"])] {
			case "done":
				icon = "✅"
			case "cancelled":
				icon = "🗑️"
			case "blocked":
				icon = "⛔"
			case "review":
				icon = "👀"
			}
			what = icon + " " + ev(e["old"]) + " → " + ev(e["new"])
			switch ncat := st.cat[pyStr(e["new"])]; {
			case ncat == "done" && o.hl["done"] && isToday:
				glow = "done"
			case (ncat == "blocked" || ncat == "review") && o.hl[ncat]:
				glow = ncat
			}
		case "owner":
			what = "👤 担当 " + orStr(ev(e["old"]), "(なし)") + " → " + orStr(ev(e["new"]), "(なし)")
		case "comment":
			what = "💬 " + ev(e["new"])
		}
		if glow == "" && o.who != "" && pyStr(e["actor"]) == o.who {
			glow = "who"
		}
		if glow != "" {
			what = `<span class="gtext` + glowCls(glow) + `">` + what + `</span>`
		}
		rows = append(rows, []string{ev(e["created_at"]), tlink(e["task_id"]), ev(e["title"]), what, ev(e["actor"])})
	}
	body.WriteString(`<h2>最近の動き</h2>` + table([]string{"時刻(UTC)", "タスク", "題", "動き", "誰が"}, rows))

	// 図の値の表(色に頼らずに読めるように)
	var trs [][]string
	for i := len(pts) - 1; i >= 0; i-- {
		p := pts[i]
		trs = append(trs, []string{p.day.Format("2006-01-02"), strconv.Itoa(p.created), strconv.Itoa(p.started), strconv.Itoa(p.closed),
			strconv.Itoa(p.created - p.started), strconv.Itoa(p.started - p.closed)})
	}
	body.WriteString(`<details><summary>累積フローの値(表)</summary>` +
		table([]string{"日付(UTC)", "作成の累計", "着手の累計", "完了の累計", "未着手", "進行中"}, trs) + `</details>`)
	return "ダッシュボード", body.String()
}

// dashSprints はスプリントの選択肢(閉じていないものと、閉じたものの新しい 3 つ)。
// o.sprint が選択肢にあれば、そのチケットの id を o.ids に埋める(無いスプリントなら選択を外す)。
func (v *sv) dashSprints(o *dashOpts) []dashSprint {
	if !v.hasSprints() {
		o.sprint = ""
		return nil
	}
	var out []dashSprint
	closed := 0
	found := false
	for _, x := range appticket.SprintRows(v.qChecked, "") {
		id := "S-" + pyStr(x["id"])
		st := pyStr(x["state"])
		if st == "closed" {
			if closed >= 3 && id != o.sprint {
				continue
			}
			closed++
		}
		label := id + " " + pyStr(x["name"])
		if st != "active" {
			label += "(" + st + ")"
		}
		out = append(out, dashSprint{id, label})
		if id == o.sprint {
			found = true
		}
	}
	if !found {
		o.sprint = ""
		return out
	}
	n := strings.TrimPrefix(o.sprint, "S-")
	o.ids = map[string]bool{}
	for _, id := range appticket.SprintTaskIDs(v.qChecked, n) {
		o.ids[id] = true
	}
	return out
}
