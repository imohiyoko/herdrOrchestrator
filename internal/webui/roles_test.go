package webui

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// ロールの一覧と編集(GET / POST /roles)。書き込みは agent.role.write / edit / unset を人として呼び、ログインのパスワードを求める。
func TestRolesPost(t *testing.T) {
	pagesFixture(t)
	ts, srv := testServer(t)
	srv.Auth.Setup("alice", "correcthorse12")
	ck, _ := srv.Auth.CreateSession()
	r := do(t, ts, "GET", "/s/default/roles", ck, nil)
	if r.code != 200 || !strings.Contains(r.body, `<a href="/s/default/roles?name=hr">hr</a>`) || !strings.Contains(r.body, "<h2>役割を足す</h2>") ||
		strings.Contains(r.body, "herdr-refresh") {
		t.Fatalf("roles: %d %s", r.code, r.body)
	}
	tok := csrf(t, r.body)
	post := func(f url.Values) resp { f.Set("csrf", tok); return do(t, ts, "POST", "/s/default/roles", ck, f) }
	const pw = "correcthorse12"
	// 足す
	if r := post(url.Values{"action": {"add"}, "name": {"qa"}, "body": {"# qa\r\nテストを見る\r\n"}, "password": {"wrong"}}); r.code != 400 || !strings.Contains(r.body, "パスワードが違います") {
		t.Errorf("パスワード違い: %d", r.code)
	}
	if r := post(url.Values{"action": {"add"}, "name": {"_x"}, "body": {"x"}, "password": {pw}}); r.code != 400 || !strings.Contains(r.body, "役割名は英数字で始まり") {
		t.Errorf("_ で始まる名前: %d", r.code)
	}
	if r := post(url.Values{"action": {"add"}, "name": {"hr"}, "body": {"x"}, "password": {pw}}); r.code != 400 || !strings.Contains(r.body, "もうあります") {
		t.Errorf("ある名前: %d", r.code)
	}
	if r := post(url.Values{"action": {"add"}, "name": {"qa"}, "body": {"# qa\r\nテストを見る\r\n"}, "password": {pw}}); r.code != 302 || r.loc != "/s/default/roles?name=qa&done=role-add" {
		t.Fatalf("add: %d %s %s", r.code, r.loc, r.body)
	}
	r = do(t, ts, "GET", "/s/default/roles?name=qa", ck, nil)
	if !strings.Contains(r.body, "DB(このセッション)") || !strings.Contains(r.body, "\n# qa\nテストを見る\n</textarea>") {
		t.Fatalf("add のあと: %s", r.body)
	}
	base := regexp.MustCompile(`name=base value="([0-9a-f]+)"`).FindStringSubmatch(r.body)[1]
	// 保存(古い版からは断る)
	if r := post(url.Values{"action": {"save"}, "name": {"qa"}, "src": {"db:default"}, "base": {"0000"}, "body": {"y"}, "password": {pw}}); r.code != 400 || !strings.Contains(r.body, "本文が変わりました") {
		t.Errorf("古い版: %d", r.code)
	}
	if r := post(url.Values{"action": {"save"}, "name": {"qa"}, "src": {"db:*"}, "base": {base}, "body": {"y"}, "password": {pw}}); r.code != 400 || !strings.Contains(r.body, "出どころが変わりました") {
		t.Errorf("出どころの違い: %d", r.code)
	}
	if r := post(url.Values{"action": {"save"}, "name": {"qa"}, "src": {"db:default"}, "base": {base}, "body": {"# qa\n直した\n"}, "password": {pw}}); r.code != 302 || r.loc != "/s/default/roles?name=qa&done=role-save" {
		t.Fatalf("save: %d %s %s", r.code, r.loc, r.body)
	}
	if r := do(t, ts, "GET", "/s/default/roles?name=qa&done=role-save", ck, nil); !strings.Contains(r.body, "\n# qa\n直した\n</textarea>") || !strings.Contains(r.body, "役割を保存しました") {
		t.Errorf("save のあとの一覧: %s", r.body)
	}
	// ファイルの役割を保存すると DB の行になり、消すとファイルに戻る
	r = do(t, ts, "GET", "/s/default/roles?name=hr", ck, nil)
	if strings.Contains(r.body, "DB の行を消す") || !strings.Contains(r.body, "以後はファイルより DB の行が効きます") {
		t.Errorf("ファイルの役割: %s", r.body)
	}
	base = regexp.MustCompile(`name=base value="([0-9a-f]+)"`).FindStringSubmatch(r.body)[1]
	if r := post(url.Values{"action": {"save"}, "name": {"hr"}, "src": {"file:" + filepath.Join(os.Getenv("TB_ROLES"), "hr.md")}, "base": {base}, "body": {"# hr\n人事\n"}, "password": {pw}}); r.code != 302 {
		t.Fatalf("save hr: %d %s", r.code, r.body)
	}
	if r := post(url.Values{"action": {"unset"}, "name": {"hr"}, "src": {"db:default"}, "password": {pw}}); r.code != 302 || r.loc != "/s/default/roles?name=hr&done=role-unset" {
		t.Fatalf("unset hr: %d %s %s", r.code, r.loc, r.body)
	}
	if b, _ := os.ReadFile(filepath.Join(os.Getenv("TB_ROLES"), "hr.md")); string(b) != "# hr\n" {
		t.Errorf("ファイルは触らない: %q", b)
	}
	if r := do(t, ts, "GET", "/s/default/roles?name=hr", ck, nil); !strings.Contains(r.body, "ファイル <code>") {
		t.Errorf("unset のあと: %s", r.body)
	}
	if r := post(url.Values{"action": {"unset"}, "name": {"hr"}, "src": {"file:" + filepath.Join(os.Getenv("TB_ROLES"), "hr.md")}, "password": {pw}}); r.code != 400 || !strings.Contains(r.body, "DB の行がありません") {
		t.Errorf("ファイルの役割の unset: %d", r.code)
	}
	if r := post(url.Values{"action": {"save"}, "name": {"bad name"}, "password": {pw}}); r.code != 400 || !strings.Contains(r.body, "役割名が不正です") {
		t.Errorf("不正な名前: %d", r.code)
	}
	if r := do(t, ts, "POST", "/s/default/roles", "", url.Values{"csrf": {tok}, "action": {"unset"}, "name": {"qa"}}); r.code != 302 || r.loc != "/s/default/login" {
		t.Errorf("未ログイン: %d %s", r.code, r.loc)
	}
}
