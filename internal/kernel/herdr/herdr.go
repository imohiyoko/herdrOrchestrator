// Package herdr は herdr との境界(ADR 0002 の herdr アダプタ。taskboard/lib/transport.sh の herdr_call)。
// tb の Go 版で herdr を実行するのはこのパッケージだけにする。テストでは HERDR_BIN を疑似 herdr にする。
package herdr

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Bin は herdr の実体(HERDR_BIN。既定は PATH の herdr)。
func Bin() string {
	if b := os.Getenv("HERDR_BIN"); b != "" {
		return b
	}
	return "herdr"
}

// Mux は herdr の代わりに使っている端末の多重化ソフト。HERDR_MUX=tmux か、HERDR_BIN が lib/mux/herdr-tmux なら "tmux"、
// それ以外は "herdr"(internal/mux/tmux。tmux の上で herdr の CLI を真似る)。
func Mux() string {
	if os.Getenv("HERDR_MUX") == "tmux" || strings.HasPrefix(filepath.Base(Bin()), "herdr-tmux") {
		return "tmux"
	}
	return "herdr"
}

// IsMuxProcess は、ps の comm が pane を持つ多重化ソフトのプロセスか(呼び出し元の確かめで「herdr の中か」を見るのに使う)。
// herdr は常に。tmux は Mux() が tmux のときだけ(人がふだん使う tmux の中を agent の中と取り違えないため)。
func IsMuxProcess(comm string) bool {
	if comm == "herdr" {
		return true
	}
	return Mux() == "tmux" && (comm == "tmux" || strings.HasPrefix(comm, "tmux:"))
}

// BinEnv は子プロセスに herdr の実体を引き継ぐ環境変数(HERDR_BIN=...)。指定されていなければ ""。
// tmux の互換層が agent の pane に渡すのに使う(pane の中の tb も同じ実体を呼ぶように)。
func BinEnv() string {
	b := os.Getenv("HERDR_BIN")
	if b == "" {
		return ""
	}
	// lib/mux/herdr-tmux のような相対パスは、子の cwd(別のディレクトリ)では見つからないので絶対パスにする。
	// PATH から探す名前だけのもの(herdr)はそのまま
	if strings.ContainsRune(b, filepath.Separator) || strings.ContainsRune(b, '/') {
		if a, err := filepath.Abs(b); err == nil {
			b = a
		}
	}
	return "HERDR_BIN=" + b
}

// callTimeout は herdr の 1 回の呼び出しの上限(HERDR_CALL_TIMEOUT_SEC、既定 60 秒)。
// herdr が応答しなくても、呼び出し(tb のコマンドや Web UI の操作)が戻らなくならないようにする。超えたら子プロセスを止めて失敗にする。
func callTimeout() time.Duration {
	if v, err := strconv.ParseFloat(os.Getenv("HERDR_CALL_TIMEOUT_SEC"), 64); err == nil && v > 0 {
		return time.Duration(v * float64(time.Second))
	}
	return 60 * time.Second
}

// CallTimeout は callTimeout(呼び出し 1 回の上限)。
func CallTimeout() time.Duration { return callTimeout() }

func command(args ...string) (*exec.Cmd, context.CancelFunc) {
	return commandContext(context.Background(), args...)
}

func commandContext(parent context.Context, args ...string) (*exec.Cmd, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(parent, callTimeout())
	c := exec.CommandContext(ctx, Bin(), args...)
	c.WaitDelay = 2 * time.Second // 孫プロセスが出力を開いたままでも待ち続けない
	return c, cancel
}

// Call は herdr を引数そのままで実行し、標準出力を返す(標準エラーは捨てる。herdr_call 2>/dev/null と同じ)。
func Call(args ...string) ([]byte, error) {
	c, cancel := command(args...)
	defer cancel()
	return c.Output()
}

// CallContext は Call に ctx を足したもの。ctx の期限か取り消しで子プロセスを止めて失敗する(上限 HERDR_CALL_TIMEOUT_SEC も効く)。
func CallContext(ctx context.Context, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, cancel := commandContext(ctx, args...)
	defer cancel()
	return c.Output()
}

// Agent は herdr agent list の 1 件(使う項目だけ)。
type Agent struct {
	PaneID       string `json:"pane_id"`
	Name         string `json:"name"`
	AgentStatus  any    `json:"agent_status"`
	AgentSession struct {
		Value string `json:"value"`
	} `json:"agent_session"`
}

// Agents は herdr agent list の .result.agents。
func Agents() ([]Agent, error) {
	out, err := Call("agent", "list")
	if err != nil {
		return nil, err
	}
	return ParseAgents(out)
}

// ParseAgents は herdr agent list の出力を読む(読めなければ err)。
func ParseAgents(out []byte) ([]Agent, error) {
	var r struct {
		Result struct {
			Agents []json.RawMessage `json:"agents"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return nil, err
	}
	var as []Agent
	for _, raw := range r.Result.Agents {
		var a Agent
		if json.Unmarshal(raw, &a) == nil {
			as = append(as, a)
		}
	}
	return as, nil
}

// CallCombined は herdr を実行し、標準出力と標準エラーをまとめて返す(out=$(herdr_call ... 2>&1) と同じ)。
func CallCombined(args ...string) ([]byte, error) {
	c, cancel := command(args...)
	defer cancel()
	return c.CombinedOutput()
}
