//go:build !unix

package tmux

import "time"

// lockFile は tmux の無い環境(Windows)では何もしない(この互換層は使えない)。
func lockFile(string, time.Duration) (func(), error) { return func() {}, nil }
