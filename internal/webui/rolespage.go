package webui

import (
	"context"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	appagent "github.com/imohiyoko/herdrorchestrator/internal/app/agent"
)

// rolespage.go はロールの一覧と編集(/roles)。
// 読むのは agent.role.defs、書くのは agent.role.write / agent.role.edit / agent.role.unset(tb role-write / role-edit / role-unset と同じ操作)。
// 役割は policy の主体(@役割)の当たり方を変えるので、書くときは policy と同じくログインのパスワードを求める。

// reNewRole は Web UI から作れる役割名(_ で始まる名前は tb の一覧に出ないので作らせない)。
var reNewRole = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// roleDefs は役割の定義(名前の順。_common と @map が先)。
func roleDefs(sess string) ([]appagent.RoleDef, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c, err := appClient(sess)
	if err != nil {
		return nil, "役割を読めませんでした(" + Clean(err.Error()) + ")"
	}
	var res appagent.RoleDefsResult
	if err := c.Call(ctx, app.Human(), "agent.role.defs", struct{}{}, &res); err != nil {
		return nil, "役割を読めませんでした(" + strings.TrimPrefix(refusedMsg(err), "断りました: ") + ")"
	}
	return res.Roles, ""
}

func findRole(defs []appagent.RoleDef, name string) (appagent.RoleDef, bool) {
	for _, d := range defs {
		if d.Name == name {
			return d, true
		}
	}
	return appagent.RoleDef{}, false
}

// roleSrcLabel は出どころの表示。
func roleSrcLabel(src string) string {
	switch {
	case src == "db:*":
		return "DB(全セッション共通)"
	case strings.HasPrefix(src, "db:"):
		return "DB(このセッション)"
	case strings.HasPrefix(src, "file:"):
		return "ファイル <code>" + E(strings.TrimPrefix(src, "file:")) + "</code>"
	}
	return E(src)
}

// roleSummary は本文の最初の意味のある行(見出しの # は落とす)。
func roleSummary(body string) string {
	for _, l := range strings.Split(body, "\n") {
		l = strings.TrimFunc(strings.TrimLeft(strings.TrimFunc(Clean(l), pyIsSpace), "#"), pyIsSpace)
		if l != "" {
			return runesUpTo(l, 80)
		}
	}
	return ""
}

func roleNameNote(name string) string {
	switch name {
	case "_common":
		return "全 agent に渡す共通の決まり"
	case "@map":
		return "agent 名 → 役割の対応(<code>&lt;名前のパターン&gt; = &lt;役割,...&gt;</code>)"
	}
	return ""
}

func (s *Server) pageRoles(q *rq, c pageCtx) (string, string) {
	c.opts.norefresh = true
	v := q.data()
	defs, derr := roleDefs(q.name)
	var b strings.Builder
	b.WriteString(doneNotice(c) + editErr(c) + errHTML(derr))
	// 動いている agent をロールごとに(agent 一覧の「ロール別」と同じ引き方)
	agents, aerr := getAgents(q.name)
	reg := v.agentRegistry()
	holders := map[string][]string{}
	for _, a := range agents {
		for _, r := range strings.Split(v.regRole(reg, orEmpty(a["name"])), ",") {
			if r != "" {
				holders[r] = append(holders[r], alink(a, ""))
			}
		}
	}
	b.WriteString(`<p>agent に渡す役割の定義です。policy の主体 <code>@役割</code> はここの役割で当たります(<a href="/perms">権限</a>)。` +
		`名前を押すと本文を見て編集できます。</p>`)
	var rows [][]string
	for _, d := range defs {
		name := `<a href="/roles?` + pyURLEncode(kvs{{"name", d.Name}}) + `">` + E(d.Name) + `</a>`
		desc := roleNameNote(d.Name)
		if desc == "" {
			desc = E(orStr(roleSummary(d.Body), "-"))
		}
		who := "-"
		if d.Name != "_common" && d.Name != "@map" {
			if hs := holders[d.Name]; len(hs) > 0 {
				who = strings.Join(hs, ", ")
			}
		}
		rows = append(rows, []string{name, roleSrcLabel(d.Src), desc, who})
	}
	b.WriteString(table([]string{"ロール", "出どころ", "説明(本文の最初の行)", "動いている agent"}, rows))
	if aerr != "" {
		b.WriteString(`<p class=note>動いている agent は読めませんでした: ` + E(aerr) + `</p>`)
	}
	var none []string
	for r := range holders {
		if _, ok := findRole(defs, r); !ok {
			none = append(none, E(r))
		}
	}
	sort.Strings(none)
	if len(none) > 0 && derr == "" {
		b.WriteString(`<p class=warn>定義の無いロールを持つ agent がいます: ` + strings.Join(none, ", ") + `</p>`)
	}
	if name := c.one("name"); name != "" && derr == "" {
		b.WriteString(s.roleEditForm(c, defs, name))
	}
	if derr == "" {
		b.WriteString(roleNewForm(c))
	}
	b.WriteString(`<p class=note>書き込みは <code>tb role-edit</code> / <code>role-write</code> / <code>role-unset</code> と同じ操作が行い、検査も同じです。` +
		`変更の履歴は <code>tb role-log</code>。動いている agent に新しい本文を渡すには <code>tb role-broadcast</code>。</p>`)
	return "ロール", b.String()
}

func passwordField() string {
	return `<label>ログインのパスワード(役割は権限の当たり方を変えるので確かめます) <input type=password name=password required autocomplete=current-password></label> `
}

// roleEditForm は 1 つの役割の本文と編集フォーム。
func (s *Server) roleEditForm(c pageCtx, defs []appagent.RoleDef, name string) string {
	d, ok := findRole(defs, name)
	h := "<h2 id=edit>" + E(name) + "</h2>"
	if !ok {
		return h + `<p class=note>その役割の定義はありません。</p>`
	}
	if c.csrf == "" {
		return h + `<pre>` + E(d.Body) + `</pre>`
	}
	if !editable(d.Body) || utf8.RuneCountInString(d.Body) > configMax {
		return h + `<p class=note>本文に制御文字が含まれるか大きすぎるので、Web UI からは書きません(手元で tb role-edit ` + E(name) + `)。</p>`
	}
	text, base := normText(d.Body), textHash(d.Body)
	if c.draft != nil && c.draft["action"] == "save" && c.draft["name"] == name && c.draft["base"] != "" {
		text, base = normText(c.draft["body"]), c.draft["base"]
	}
	dest := "DB のこのセッションの行"
	switch {
	case d.Src == "db:*":
		dest = "DB の全セッション共通の行(<code>*</code>)"
	case strings.HasPrefix(d.Src, "file:"):
		dest = "DB のこのセッションの行(以後はファイルより DB の行が効きます)"
	}
	hid := `<input type=hidden name=csrf value="` + E(c.csrf) + `"><input type=hidden name=name value="` + E(name) + `">` +
		`<input type=hidden name=src value="` + E(d.Src) + `">` // 表示した保存先(出どころ)と違う行に書かないように
	n := strings.Count(text, "\n") + 3
	out := h + `<p>今の出どころ: ` + roleSrcLabel(d.Src) + `。保存先: ` + dest + `</p>` +
		`<form method=post action="/roles">` + hid + `<input type=hidden name=action value=save>` +
		`<input type=hidden name=base value="` + E(base) + `">` + textarea("body", text, min(max(n, 8), 40)) +
		`<p>` + passwordField() + `<button type=submit>保存</button></p></form>`
	if strings.HasPrefix(d.Src, "db:") {
		out += `<form method=post action="/roles">` + hid + `<input type=hidden name=action value=unset>` +
			`<p>` + passwordField() + `<button type=submit>DB の行を消す</button> ` +
			`<span class=note>同じ名前のファイルがあれば、以後はそのファイルが効きます。</span></p></form>`
	}
	return out
}

// roleNewForm は「役割を足す」。
func roleNewForm(c pageCtx) string {
	if c.csrf == "" {
		return ""
	}
	d := c.draft
	if d == nil || d["action"] != "add" {
		d = form{}
	}
	text := d["body"]
	if text == "" {
		text = "# 役割名\n\n"
	}
	return `<h2>役割を足す</h2><form method=post action="/roles"><input type=hidden name=csrf value="` + E(c.csrf) + `">` +
		`<input type=hidden name=action value=add><p><label>名前 <input type=text name=name required maxlength=64 size=20 ` +
		`pattern="[A-Za-z0-9][A-Za-z0-9._\-]{0,63}" value="` + E(d["name"]) + `"></label> ` +
		`<span class=note>英数字で始まり、英数字と . _ - の 64 字以内</span></p>` + textarea("body", normText(text), 10) +
		`<p>` + passwordField() + `<button type=submit>足す</button></p></form>` +
		`<p class=note>足した役割は DB のこのセッションの行に書きます。agent に付けるには agent の画面か <code>tb role-set</code>、` +
		`または上の <code>@map</code> に対応を書きます。</p>`
}

func (s *Server) postRoles(q *rq, f form) (string, string, string, func(pageCtx) (string, string, string)) {
	name := f["name"]
	back := "/roles"
	if f["action"] != "add" && name != "" {
		back += "?" + pyURLEncode(kvs{{"name", name}})
	}
	render := func(c pageCtx) (string, string, string) {
		if f["action"] != "add" {
			c.qs["name"] = []string{name}
		}
		t, b := s.pageRoles(q, c)
		return t, b, "/roles"
	}
	if !appagent.ValidRoleKey(name) {
		return "/roles", "", "役割名が不正です(英数字・_ で始まり、英数字と . _ - の 64 字以内、または @map)", render
	}
	switch f["action"] {
	case "save", "unset", "add":
	default:
		return "", "", "", nil
	}
	a := s.Auth
	if wait := a.LockedFor(); wait > 0 {
		return back, "", "パスワードの失敗が続いたため一時的にロックしています。約 " + strconv.Itoa(wait) + " 秒後にやり直してください", render
	}
	if !a.Attempt(a.Username(), runeCut(f["password"], MaxField)) {
		time.Sleep(FailDelay())
		return back, "", "パスワードが違います", render
	}
	defs, derr := roleDefs(q.name)
	if derr != "" {
		return back, "", derr, render
	}
	cur, found := findRole(defs, name)
	if f["action"] != "add" && found && f["src"] != cur.Src {
		return back, "", "編集を始めたあとで役割の出どころが変わりました(保存先が変わるため書きません)。画面を開き直してください", render
	}
	switch f["action"] {
	case "add":
		if !reNewRole.MatchString(name) || name == "README" {
			return "/roles", "", "役割名は英数字で始まり、英数字と . _ - の 64 字以内です(README は使えません)", render
		}
		if found {
			return "/roles", "", "その役割はもうあります(一覧から選んで編集してください)", render
		}
		body := normText(f["body"])
		if strings.TrimFunc(body, pyIsSpace) == "" {
			return "/roles", "", "本文が空です", render
		}
		if utf8.RuneCountInString(body) > configMax || !editable(body) {
			return "/roles", "", "本文が大きすぎるか、使えない文字(制御文字)を含みます", render
		}
		var r appagent.RoleResult
		if msg := callEdit(q.name, "agent.role.write", appagent.RoleWriteReq{Name: name, Body: strings.TrimRight(body, "\n")}, &r, &r.Pending); msg != "" {
			return "/roles", "", msg, render
		}
		return "/roles?" + pyURLEncode(kvs{{"name", name}}), "role-add", "", render
	case "save":
		if !found {
			return back, "", "その役割の定義はありません", render
		}
		if f["base"] != textHash(cur.Body) {
			return back, "", "編集を始めたあとで本文が変わりました。画面を開き直して、今の内容から編集してください", render
		}
		body := normText(f["body"])
		if strings.TrimFunc(body, pyIsSpace) == "" {
			return back, "", "本文が空です(消すときは「DB の行を消す」)", render
		}
		if utf8.RuneCountInString(body) > configMax || !editable(body) {
			return back, "", "本文が大きすぎるか、使えない文字(制御文字)を含みます", render
		}
		if body == normText(cur.Body) {
			return back, "role-save", "", render
		}
		var r appagent.RoleResult
		in := appagent.RoleWriteReq{Name: name, Body: strings.TrimRight(body, "\n"), Shared: cur.Src == "db:*"}
		if msg := callEdit(q.name, "agent.role.edit", in, &r, &r.Pending); msg != "" {
			return back, "", msg, render
		}
		return back, "role-save", "", render
	default: // unset
		if !found || !strings.HasPrefix(cur.Src, "db:") {
			return back, "", "DB の行がありません(ファイルの役割は手元で消してください)", render
		}
		var r appagent.RoleResult
		if msg := callEdit(q.name, "agent.role.unset", appagent.RoleUnsetReq{Name: name, Shared: cur.Src == "db:*"}, &r, &r.Pending); msg != "" {
			return back, "", msg, render
		}
		if !r.Found {
			back = "/roles"
		}
		return back, "role-unset", "", render
	}
}
