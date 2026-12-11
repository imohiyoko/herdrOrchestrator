//go:build unix

package tmux

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// 同じ lock を取り合っても、持っているのは常に 1 つだけ。外せば次が取れる。
func TestLockFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	var holders, maxHolders atomic.Int32
	done := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() {
			unlock, err := lockFile(path, 10*time.Second)
			if err != nil {
				done <- err
				return
			}
			n := holders.Add(1)
			for {
				m := maxHolders.Load()
				if n <= m || maxHolders.CompareAndSwap(m, n) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			holders.Add(-1)
			unlock()
			done <- nil
		}()
	}
	for i := 0; i < 8; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if maxHolders.Load() != 1 {
		t.Errorf("同時に持っていた数 = %d", maxHolders.Load())
	}
	unlock, _ := lockFile(path, time.Second)
	if _, err := lockFile(path, 50*time.Millisecond); err == nil {
		t.Errorf("持たれている lock が取れた")
	}
	unlock()
}
