package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	appagent "github.com/imohiyoko/herdrorchestrator/internal/app/agent"
)

// agent.role.defs は役割の名前・出どころ・本文(tb role-list の並び。DB の行がファイルより勝つ)。agent も読める。
func TestRoleDefs(t *testing.T) {
	env, _ := fixture(t, "")
	dir := t.TempDir()
	t.Setenv("TB_ROLES", dir)
	os.WriteFile(filepath.Join(dir, "_common.md"), []byte("共通\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "hr.md"), []byte("# hr\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("x\n"), 0o644)
	if _, e := callOp[appagent.RoleResult](t, env, app.Human(), "agent.role.write", appagent.RoleWriteReq{Name: "qa", Body: "# qa"}); e != nil {
		t.Fatal(e)
	}
	if _, e := callOp[appagent.RoleResult](t, env, app.Human(), "agent.role.write", appagent.RoleWriteReq{Name: "hr", Body: "# hr db", Shared: true}); e != nil {
		t.Fatal(e)
	}
	for _, by := range []string{"human", "w1"} {
		p := app.Human()
		if by != "human" {
			p = app.Agent(by)
		}
		r, e := callOp[appagent.RoleDefsResult](t, env, p, "agent.role.defs", struct{}{})
		if e != nil {
			t.Fatalf("%s: %v", by, e)
		}
		want := []appagent.RoleDef{{Name: "_common", Src: "file:" + filepath.Join(dir, "_common.md"), Body: "共通"},
			{Name: "hr", Src: "db:*", Body: "# hr db"}, {Name: "qa", Src: "db:default", Body: "# qa"}}
		if len(r.Roles) != len(want) {
			t.Fatalf("%s: %+v", by, r.Roles)
		}
		for i := range want {
			if r.Roles[i] != want[i] {
				t.Errorf("%s: %d: %+v (want %+v)", by, i, r.Roles[i], want[i])
			}
		}
	}
}
