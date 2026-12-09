package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ダッシュボード(/dashboard)の累積フローの数え方と、画面に出るもの。

const dashFixtureSQL = `
INSERT INTO tasks (id, project, title, status, owner_agent, created_at, updated_at, herdr_session) VALUES
 ('T-p-1', 'p', 'done via events', 'done', 'alpha', '2026-03-01T09:00:00Z', '2026-03-03T10:00:00Z', 'default'),
 ('T-p-2', 'p', 'active without events', 'in_progress', 'beta', '2026-03-02T09:00:00Z', '2026-03-03T09:00:00Z', 'default'),
 ('T-p-3', 'p', 'new <today>', 'todo', NULL, '2026-03-04T08:00:00Z', '2026-03-04T08:00:00Z', 'default'),
 ('T-p-4', 'p', 'old cancelled', 'cancelled', 'alpha', '2026-02-01T09:00:00Z', '2026-03-04T07:00:00Z', 'default'),
 ('T-p-5', 'p', 'back to todo', 'todo', 'beta', '2026-03-01T09:00:00Z', '2026-03-03T09:00:00Z', 'default'),
 ('T-p-9', 'p', 'other session', 'todo', NULL, '2026-03-01T09:00:00Z', '2026-03-01T09:00:00Z', 'other');
INSERT INTO task_events (herdr_session, task_id, kind, old, new, actor, created_at) VALUES
 ('default', 'T-p-1', 'created', NULL, 'todo', 'human', '2026-03-01T09:00:00Z'),
 ('default', 'T-p-1', 'status', 'todo', 'in_progress', 'alpha', '2026-03-02T09:00:00Z'),
 ('default', 'T-p-1', 'status', 'in_progress', 'done', 'alpha', '2026-03-03T10:00:00Z'),
 ('default', 'T-p-5', 'status', 'todo', 'in_progress', 'beta', '2026-03-02T09:00:00Z'),
 ('default', 'T-p-5', 'status', 'in_progress', 'todo', 'beta', '2026-03-03T09:00:00Z'),
 ('default', 'T-p-1', 'comment', NULL, 'progress', 'alpha', '2026-03-02T10:00:00Z'),
 ('default', 'T-p-1', 'title', 'a', 'b', 'alpha', '2026-03-02T11:00:00Z'),
 ('other', 'T-p-9', 'status', 'todo', 'done', 'zeta', '2026-03-02T09:00:00Z');
`

func dashNow(t *testing.T) {
	nowFn = func() time.Time { return time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { nowFn = time.Now })
}

func TestDashboardFlow(t *testing.T) {
	testDB(t, dashFixtureSQL)
	dashNow(t)
	v := newSV("default")
	defer v.close()
	tasks := v.flowTasks()
	if len(tasks) != 5 {
		t.Fatalf("tasks=%d(他のセッションを含めない)", len(tasks))
	}
	pts := flowSeries(tasks, time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC), 4)
	got := make([][3]int, len(pts))
	for i, p := range pts {
		got[i] = [3]int{p.created, p.started, p.closed}
	}
	// 日ごとの終わりの [作成, 着手, 完了] の累計。03-01 の終わりまでに作ったのは T-p-4・T-p-1・T-p-5。
	// T-p-5 は todo に戻したので着手に数えない。T-p-2 は履歴が無いので更新の時刻(03-03)で着手。
	// 今日(03-04)は T-p-3 を作り、T-p-4 を閉じた(履歴が無いので更新の時刻)
	want := [][3]int{{3, 0, 0}, {4, 1, 0}, {4, 2, 1}, {5, 3, 2}}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s: got %v want %v", pts[i].day.Format("01-02"), got[i], want[i])
		}
	}
	if pts[0].day.Format("2006-01-02") != "2026-03-01" || pts[3].day.Format("2006-01-02") != "2026-03-04" {
		t.Errorf("days: %v .. %v", pts[0].day, pts[3].day)
	}
}

func TestDashboardPage(t *testing.T) {
	testDB(t, dashFixtureSQL)
	dashNow(t)
	s := &Server{}
	q := &rq{name: "default"}
	defer func() { q.v.close() }()
	title, body := s.pageDashboard(q, pageCtx{opts: &pageOpts{}})
	if title != "ダッシュボード" {
		t.Errorf("title=%q", title)
	}
	for _, x := range []string{
		`<svg class=cfd`, `<title>2026-03-04 作成 5 / 着手 3 / 完了 2(未着手 2・着手済み 1)</title>`,
		`<span class=tlabel>未完了</span><span class=tval>3</span>`,
		`<span class=tlabel>今日</span><span class=tval><span class=up>+1</span> <span class=dn>✓1</span></span>`,
		`<span class=tlabel>直近 30 日の完了</span><span class=tval>2</span><span class=tsub>その前の 30 日から +2</span>`, `<h2>累積フロー(直近 30 日)</h2>`,
		`href="/tasks?status=in_progress&amp;view=all"`, `href="/tasks?owner=alpha&amp;view=all"`, `✓2 <span class=note>残り 0</span>`,
		`✅ in_progress → done`, `💬 progress`, `<details><summary>累積フローの値(表)</summary>`,
	} {
		if !strings.Contains(body, x) {
			t.Errorf("本文に %q が無い", x)
		}
	}
	for _, x := range []string{"other session", "zeta", "<today>", "<form", "<script"} {
		if strings.Contains(body, x) {
			t.Errorf("本文に %q がある", x)
		}
	}
}

func TestDashboardLanes(t *testing.T) {
	testDB(t, dashFixtureSQL)
	dashNow(t)
	v := newSV("default")
	defer v.close()
	got := v.dashLanes(pageCtx{csrf: "X"}, dashOpts{days: dashDays, hl: map[string]bool{}})
	for _, x := range []string{
		`<div class="lane lane-todo" data-to="todo"><h3>未着手 <span class=note>2</span></h3>`,
		`<div class="lane lane-active" data-to="in_progress"><h3>進行中 <span class=note>1</span></h3>`,
		`<div class=tcard draggable=true data-id="T-p-2" data-status="in_progress">`,
		`<form method=post action="/task-status" id=dndform hidden><input type=hidden name=csrf value="X"><input type=hidden name=id value="">` +
			`<input type=hidden name=status value=""><input type=hidden name=back value="/dashboard"></form>`,
		`<input type=hidden name=id value="T-p-2"><input type=hidden name=back value="/dashboard">` +
			`<button type=submit name=status value="review" class="mv mv-review" title="review へ">レビューへ</button>` +
			`<button type=submit name=status value="done" class="mv mv-done" title="done へ">完了</button></form>`,
		`<button type=submit name=status value="in_progress" class="mv mv-active" title="in_progress へ">着手</button>`,
		`new &lt;today&gt;`,
	} {
		if !strings.Contains(got, x) {
			t.Errorf("レーンに %q が無い:\n%s", x, got)
		}
	}
	if strings.Contains(got, "T-p-1") || strings.Contains(got, "T-p-4") || strings.Contains(got, "T-p-9") {
		t.Errorf("閉じたチケット・他のセッションが出る: %s", got)
	}
	if ro := v.dashLanes(pageCtx{}, dashOpts{days: dashDays, hl: map[string]bool{}}); strings.Contains(ro, "<form") || strings.Contains(ro, "draggable") || strings.Contains(ro, "data-to") {
		t.Errorf("CSRF の無い画面にフォーム: %s", ro)
	}
}

func TestDashboardEmpty(t *testing.T) {
	testDB(t, "")
	dashNow(t)
	s := &Server{}
	q := &rq{name: "default"}
	defer func() { q.v.close() }()
	_, body := s.pageDashboard(q, pageCtx{opts: &pageOpts{}})
	if !strings.Contains(body, "まだチケットがありません") || strings.Contains(body, "<svg") {
		t.Errorf("空のとき: %s", body)
	}
}

func TestNiceMax(t *testing.T) {
	for n, want := range map[int]int{0: 4, 3: 4, 4: 4, 5: 8, 9: 12, 17: 20, 23: 24, 37: 40, 40: 40, 41: 80, 99: 120, 130: 160, 250: 280} {
		if got := niceMax(n); got != want {
			t.Errorf("niceMax(%d)=%d want %d", n, got, want)
		}
	}
}

func TestDashOptsParse(t *testing.T) {
	o, ex := parseDashOpts(nil)
	if ex || o.days != 30 || !o.hl["blocked"] || len(o.hl) != 1 || o.who != "" {
		t.Errorf("既定: %+v %v", o, ex)
	}
	o, ex = parseDashOpts(map[string][]string{"days": {"7"}, "hl": {"stale,new,bogus"}, "who": {" alpha "}})
	if !ex || o.days != 7 || !o.hl["stale"] || !o.hl["new"] || o.hl["blocked"] || o.hl["bogus"] || o.who != "alpha" {
		t.Errorf("指定: %+v", o)
	}
	if q := o.query(); q != "days=7&hl=stale%2Cnew&who=alpha" {
		t.Errorf("query=%q", q)
	}
	if o, ex = parseDashOpts(map[string][]string{"who": {"alpha"}}); !ex || o.who != "alpha" || o.days != 30 || !o.hl["blocked"] {
		t.Errorf("who だけの指定も明示: %+v %v", o, ex)
	}
	now := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	if !isStale(now.Add(-72*time.Hour), now) || isStale(now.Add(-72*time.Hour+time.Second), now) {
		t.Error("3 日ちょうどから「動きのない」")
	}
	o, _ = parseDashOpts(map[string][]string{"days": {"45"}, "hl": {"none"}})
	if o.days != 30 || len(o.hl) != 0 || o.query() != "days=30&hl=none" {
		t.Errorf("知らない期間・空: %+v %s", o, o.query())
	}
}

func TestDashboardPeriodAndGlow(t *testing.T) {
	testDB(t, dashFixtureSQL)
	dashNow(t)
	s := &Server{}
	q := &rq{name: "default"}
	defer func() { q.v.close() }()
	qs := map[string][]string{"days": {"7"}, "hl": {"stale,new,review"}, "who": {"beta"}}
	_, body := s.pageDashboard(q, pageCtx{csrf: "X", opts: &pageOpts{}, qs: qs})
	for _, x := range []string{
		`<h2>累積フロー(直近 7 日)</h2>`, `<span class=tlabel>直近 7 日の完了</span>`, `<h2>担当ごと(直近 7 日)</h2>`,
		`<a class="dchip on" aria-current="true" href="/dashboard?days=7&amp;hl=review%2Cstale%2Cnew&amp;who=beta">7 日</a>`,
		`href="/dashboard?days=30&amp;hl=review%2Cstale%2Cnew&amp;who=beta">30 日</a>`,
		// 光らせるものを切る・足すリンク
		`<a class="dchip g-stale on" aria-pressed="true" href="/dashboard?days=7&amp;hl=review%2Cnew&amp;who=beta">`,
		`<a class="dchip g-blocked" href="/dashboard?days=7&amp;hl=blocked%2Creview%2Cstale%2Cnew&amp;who=beta">`,
		`<a class="dchip g-who on" aria-pressed="true" href="/dashboard?days=7&amp;hl=review%2Cstale%2Cnew">`,
		// 今日できた T-p-3、担当 beta の T-p-2(動きは 03-03 なので 3 日以上ではない)
		`<div class="tcard glow g-new" draggable=true data-id="T-p-3"`,
		`<div class="tcard glow g-who" draggable=true data-id="T-p-2"`,
		`class="tile glow g-new"`, `<a class="bar glow g-who" href="/tasks?owner=beta`,
		`<span class="gtext glow g-who">`,
	} {
		if !strings.Contains(body, x) {
			t.Errorf("本文に %q が無い", x)
		}
	}
	if strings.Contains(body, `<h2>累積フロー(直近 30 日)</h2>`) {
		t.Error("期間が変わっていない")
	}
}

func TestDashOptsCookie(t *testing.T) {
	testDB(t, dashFixtureSQL)
	dashNow(t)
	s := &Server{}
	// クエリで選ぶとクッキーに残る
	w := httptest.NewRecorder()
	q := &rq{name: "default", w: w, r: httptest.NewRequest("GET", "/s/default/dashboard?days=14&hl=none", nil)}
	s.pageDashboard(q, pageCtx{opts: &pageOpts{}, qs: map[string][]string{"days": {"14"}, "hl": {"none"}}})
	q.v.close()
	ck := w.Header().Get("Set-Cookie")
	if !strings.HasPrefix(ck, "herdr_dash=days%3D14%26hl%3Dnone;") {
		t.Fatalf("Set-Cookie=%q", ck)
	}
	// クエリなしで開くとクッキーの値で描く(クッキーは書き直さない)
	r := httptest.NewRequest("GET", "/s/default/dashboard", nil)
	r.Header.Set("Cookie", strings.SplitN(ck, ";", 2)[0])
	w = httptest.NewRecorder()
	q = &rq{name: "default", w: w, r: r}
	defer func() { q.v.close() }()
	_, body := s.pageDashboard(q, pageCtx{opts: &pageOpts{}})
	if !strings.Contains(body, `<h2>累積フロー(直近 14 日)</h2>`) || strings.Contains(body, "glow") {
		t.Errorf("クッキーの設定で描いていない")
	}
	if w.Header().Get("Set-Cookie") != "" {
		t.Errorf("クエリなしで書き直した")
	}
}

func TestDashboardHideBands(t *testing.T) {
	o, ex := parseDashOpts(map[string][]string{"hide": {"done,bogus"}})
	if !ex || !o.hide["done"] || len(o.hide) != 1 || o.query() != "days=30&hide=done&hl=blocked" {
		t.Errorf("hide: %+v %s", o, o.query())
	}
	if o, _ = parseDashOpts(map[string][]string{"hide": {"done,started,todo"}}); len(o.hide) != 0 {
		t.Errorf("全部は隠さない: %+v", o.hide)
	}
	pts := []flowPoint{{day: time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC), created: 10, started: 8, closed: 6},
		{day: time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC), created: 12, started: 9, closed: 7}}
	full := flowSVG(pts, nil)
	if !strings.Contains(full, ">完了 7</text>") || !strings.Contains(full, "<polyline") || strings.Count(full, "<polygon") != 3 {
		t.Errorf("全部: %s", full)
	}
	// 完了を隠すと、着手済み 2 + 未着手 3 = 5 が上端(目盛りは 8 まで)
	got := flowSVG(pts, map[string]bool{"done": true})
	if strings.Contains(got, ">完了 ") || strings.Contains(got, "<polyline") || strings.Count(got, "<polygon") != 2 ||
		!strings.Contains(got, ">着手済み 2</text>") || !strings.Contains(got, ">未着手 3</text>") || !strings.Contains(got, "class=ax>8</text>") {
		t.Errorf("完了を隠す: %s", got)
	}
	tg := cfdToggles(dashOpts{days: 30, hl: map[string]bool{}, hide: map[string]bool{"done": true, "todo": true}})
	if !strings.Contains(tg, `<span class="dchip on" aria-pressed="true" title="最後の帯は隠せません">`) ||
		!strings.Contains(tg, `<a class="dchip" href="/dashboard?days=30&amp;hide=todo&amp;hl=none">`) {
		t.Errorf("切り替え: %s", tg)
	}
}

func TestDashboardSprint(t *testing.T) {
	testDB(t, dashFixtureSQL+`
INSERT INTO sprints (id, project, name, state, created_at, herdr_session) VALUES
 ('p-3', 'p', 'march', 'active', '2026-03-01T00:00:00Z', 'default'),
 ('p-4', 'p', 'april', 'planned', '2026-03-01T00:00:00Z', 'default');
UPDATE tasks SET sprint_id='p-3' WHERE id IN ('T-p-1','T-p-2');`)
	dashNow(t)
	s := &Server{}
	q := &rq{name: "default"}
	defer func() { q.v.close() }()
	_, body := s.pageDashboard(q, pageCtx{csrf: "X", opts: &pageOpts{}, qs: map[string][]string{"sprint": {"S-p-3"}}})
	for _, x := range []string{
		`<a class="dchip on" aria-current="true" href="/dashboard?days=30&amp;hl=blocked&amp;sprint=S-p-3">S-p-3 march</a>`,
		`href="/dashboard?days=30&amp;hl=blocked&amp;sprint=S-p-4">S-p-4 april(planned)</a>`,
		`<a class=dchip href="/dashboard?days=30&amp;hl=blocked">すべて</a>`,
		`<span class=tlabel>未完了</span><span class=tval>1</span>`, `data-id="T-p-2"`, `✅ in_progress → done`,
	} {
		if !strings.Contains(body, x) {
			t.Errorf("本文に %q が無い", x)
		}
	}
	for _, x := range []string{`data-id="T-p-3"`, `data-id="T-p-5"`, `>T-p-5<`} {
		if strings.Contains(body, x) {
			t.Errorf("スプリント外の %q が出る", x)
		}
	}
	_, body = s.pageDashboard(q, pageCtx{opts: &pageOpts{}, qs: map[string][]string{"sprint": {"S-p-4"}}})
	if !strings.Contains(body, "スプリント S-p-4 にはまだチケットがありません") {
		t.Errorf("空のスプリント: %s", body)
	}
	_, body = s.pageDashboard(q, pageCtx{opts: &pageOpts{}, qs: map[string][]string{"sprint": {"S-p-99"}}})
	if !strings.Contains(body, `<span class=tlabel>未完了</span><span class=tval>3</span>`) {
		t.Errorf("無いスプリントは絞らない")
	}
}
