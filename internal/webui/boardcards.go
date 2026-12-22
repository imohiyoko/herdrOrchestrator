package webui

import (
	"fmt"
	"strings"
)

// boardcards.go はボード(/board)のレーンとカード。
// 閉じていないカードは、ボタン 1 つか別のレーンへのドラッグ&ドロップで状態を動かせる
// (POST /task-status。書き込みは API の ticket.move を人として呼ぶ。ドロップは /dashboard.js が隠しフォームを送る)。
// 閉じた分類(done・cancelled)のレーンへは落とせない(閉じるのはボタンかタスク画面から)。

// boardMoves はカードの分類ごとのボタン(押すと移る先の分類の、最初の状態になる)。
var boardMoves = map[string][]struct{ label, cat string }{
	"todo":    {{"着手", "active"}},
	"active":  {{"レビューへ", "review"}, {"完了", "done"}},
	"review":  {{"完了", "done"}, {"差し戻し", "active"}},
	"blocked": {{"再開", "active"}},
}

// firstStatus はその分類の、設定 statuses で最初の状態(無ければ空)。
func (v *sv) firstStatus(cat string) string {
	for _, r := range v.statuses().rows {
		if r.cat == cat {
			return r.name
		}
	}
	return ""
}

// boardLanes は状態ごとのレーンにカードを並べる。cid と label は今の絞り込み(動かした後に同じ画面へ戻る)。
func (v *sv) boardLanes(c pageCtx, cid, label string, cols []string, rows []row) string {
	st := v.statuses()
	// 戻り先を送る隠し項目
	back := `<input type=hidden name=back value="/board"><input type=hidden name=sprint value="S-` + E(cid) + `">` +
		`<input type=hidden name=label value="` + E(label) + `">`
	var b strings.Builder
	b.WriteString(`<div class=lanes>`)
	for _, col := range cols {
		var cs []row
		for _, t := range rows {
			if pyStr(t["status"]) == col {
				cs = append(cs, t)
			}
		}
		cat := st.cat[col]
		_, open := boardMoves[cat]
		drop := ""
		if open && c.csrf != "" {
			drop = ` data-to="` + E(col) + `"`
		}
		fmt.Fprintf(&b, `<div class="lane lane-%s"%s><h3>%s <span class=note>%d</span></h3>`, E(cat), drop, E(col), len(cs))
		if len(cs) == 0 {
			b.WriteString(`<p class=note>(なし)</p>`)
		}
		for _, t := range cs {
			b.WriteString(v.boardCard(c, cid, back, cat, t))
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)
	if c.csrf != "" {
		c.opts.scripts = append(c.opts.scripts, "/dashboard.js")
		b.WriteString(`<form method=post action="/task-status" id=dndform hidden><input type=hidden name=csrf value="` + E(c.csrf) + `">` +
			`<input type=hidden name=id value=""><input type=hidden name=status value="">` + back + `</form>` +
			`<p class=note>カードを別のレーンへドラッグすると状態が変わります(完了・取り消しのレーンへは落とせありません)。`)
	} else {
		b.WriteString(`<p class=note>カードの状態はタスク画面の「状態を変える」で変えられます。`)
	}
	b.WriteString(`スプリントへの出し入れは手元で <code>tb update &lt;id&gt; --sprint S-n</code>。</p>`)
	return b.String()
}

func (v *sv) boardCard(c pageCtx, cid, back, cat string, t row) string {
	moves := boardMoves[cat]
	open := c.csrf != "" && len(moves) > 0
	pts := ""
	if t["points"] != nil {
		pts = fmt.Sprintf(` <span class=note>%dpt</span>`, intOf(t["points"]))
	}
	typ := ""
	if truthy(t["type"]) {
		typ = pyStr(t["type"])
	}
	card := `<div class=tcard>`
	if open {
		card = `<div class=tcard draggable=true data-id="` + ev(t["id"]) + `" data-status="` + ev(t["status"]) + `">`
	}
	card += `<div>` + tlink(t["id"]) + ` ` + priorityHTML(t["priority"]) + ` <span class=note>` + E(typ) + `</span>` + pts + `</div>` +
		`<span class=ttl>` + E(head(t["title"], titleMax)) + `</span>` +
		`<div><span class=note>` + E(orStr(truthyStr(t["owner_agent"]), "-")) + `</span> ` +
		labelsHTML(t["labels"], func(l string) string {
			return "/board?" + pyURLEncode([][2]string{{"sprint", "S-" + cid}, {"label", l}})
		}) + `</div>`
	if open {
		var btns strings.Builder
		for _, m := range moves {
			if to := v.firstStatus(m.cat); to != "" && to != pyStr(t["status"]) {
				btns.WriteString(`<button type=submit name=status value="` + E(to) + `" class="mv mv-` + m.cat + `" title="` + E(to) + ` へ">` + m.label + `</button>`)
			}
		}
		if btns.Len() > 0 {
			card += `<form method=post action="/task-status" class=qmove><input type=hidden name=csrf value="` + E(c.csrf) + `">` +
				`<input type=hidden name=id value="` + ev(t["id"]) + `">` + back + btns.String() + `</form>`
		}
	}
	return card + `</div>`
}
