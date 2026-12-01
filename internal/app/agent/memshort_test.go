package agent

import (
	"strings"
	"testing"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/memfree"
	"github.com/imohiyoko/herdrorchestrator/internal/limits"
)

func TestMemoryShort(t *testing.T) {
	orig := memfree.Percent
	defer func() { memfree.Percent = orig }()
	set := limits.Set{}
	at := func(free int, ok bool) { memfree.Percent = func() (int, bool) { return free, ok } }

	at(5, true)
	if MemoryShort(set) != "" {
		t.Error("既定(0)は見ないはず")
	}
	t.Setenv("TB_LIMIT_MIN_FREE_MEMORY_PCT", "20")
	at(19, true)
	if why := MemoryShort(set); !strings.Contains(why, "空き 19%") {
		t.Errorf("下回ったら理由が出るはず: %q", why)
	}
	at(20, true)
	if MemoryShort(set) != "" {
		t.Error("下限ちょうどは通すはず")
	}
	at(0, false)
	if MemoryShort(set) != "" {
		t.Error("読めないときは通すはず")
	}
}
