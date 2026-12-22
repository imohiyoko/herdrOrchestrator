package webui

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// 相対パス(out/T-xxx.md の形)は、開ける範囲のルートからの相対として開く。範囲の外へは出さない。
func TestOpenDocPathRelative(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("パスの区切りを / として見る")
	}
	tmp := t.TempDir()
	root := filepath.Join(tmp, "ops")
	if err := os.MkdirAll(filepath.Join(root, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "out", "T-x-1.md"), []byte("# x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "secret.md"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WEBUI_DOC_ROOTS", root)
	t.Setenv("WEBUI_TB_DB", filepath.Join(tmp, "none.db"))
	v := newSV("default")
	want, _ := filepath.EvalSymlinks(filepath.Join(root, "out", "T-x-1.md"))
	if p, why := v.openDocPath("out/T-x-1.md"); p != want {
		t.Errorf("相対パスが開けない: %q %q", p, why)
	}
	if p, _ := v.openDocPath("out/none.md"); p != "" {
		t.Errorf("無いファイルを開く判定: %q", p)
	}
	if p, _ := v.openDocPath("../secret.md"); p != "" {
		t.Errorf("ルートの外へ出られる: %q", p)
	}
}
