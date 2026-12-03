package webui

import (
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
		`<span class=tlabel>直近 7 日の完了</span><span class=tval>2</span><span class=tsub>その前の 7 日から +2</span>`,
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
	got := v.dashLanes(pageCtx{csrf: "X"})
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
	if ro := v.dashLanes(pageCtx{}); strings.Contains(ro, "<form") || strings.Contains(ro, "draggable") || strings.Contains(ro, "data-to") {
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
