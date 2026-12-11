//go:build unix

package tmux

import (
	"fmt"
	"os"
	"syscall"
	"time"
)

// lockFile は path に排他のファイルロック(flock)を掛ける。取れるまで待ち、wait を過ぎたら失敗。
// 返す関数で外す(プロセスが終われば OS が外す)。ファイル自体は消さない(消すと別のファイルにロックを掛け合ってしまう)。
func lockFile(path string, wait time.Duration) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
			f.Close()
			return nil, err
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, fmt.Errorf("送信が混み合っています(%s)", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
