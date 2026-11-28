package agent

// 制限の値を読む・変える・確かめる(tb limits get / set / unset / mode / watcher-enabled / check)。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/config"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/limits"
)

// LimitKeys は制限のキー(tb の使い方の文面にも使う)。
var LimitKeys = limits.Keys

var reWatcher = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// LimitKeyReq は agent.limits.get / unset の入力。
type LimitKeyReq struct {
	Key string `api:"key,path"`
}

// LimitSetReq は agent.limits.set の入力(Value は ” で空にする)。
type LimitSetReq struct {
	Key   string `api:"key,path"`
	Value string `api:"value"`
}

// LimitKV は制限の 1 つ。Value が空なら既定(unset)。
type LimitKV struct {
	Key   string `api:"key" json:"key"`
	Value string `api:"value" json:"value"`
	Unset bool   `api:"unset,optional" json:"unset,omitempty"`
}

// LimitModeReq は agent.limits.mode の入力。
type LimitModeReq struct {
	Mode string `api:"mode"`
}

// LimitModeResult はモードで書いた値。
type LimitModeResult struct {
	Mode   string    `api:"mode" json:"mode"`
	Values []LimitKV `api:"values" json:"values"`
}

// WatcherReq は agent.limits.watcher の入力。
type WatcherReq struct {
	Name string `api:"name,path"`
}

// WatcherResult は見張りが有効か(設定 limits の watchers にあるか)。
type WatcherResult struct {
	Enabled bool `api:"enabled" json:"enabled"`
}

// LimitCheckReq は agent.limits.check の入力(running か incident-open)。
type LimitCheckReq struct {
	What string `api:"what"`
}

// LimitCheckResult は通ったときの 1 行。
type LimitCheckResult struct {
	Text string `api:"text" json:"text"`
}

func keyOK(k string) error {
	if !slices.Contains(limits.Keys, k) {
		return define.Errorf(define.CodeInvalidArgument, "不明なキー: %s(使えるキー: %s)", k, strings.Join(limits.Keys, " "))
	}
	return nil
}

func exceeded(f string, a ...any) error {
	return &define.Error{Code: define.CodeFailedPrecondition, Message: fmt.Sprintf(f, a...), Reasons: []string{ReasonLimitExceeded}}
}

func failed(f string, a ...any) error {
	return define.Errorf(define.CodeFailedPrecondition, f, a...)
}

func withLimitsDB[T any](env *app.Env, f func(*store.DB) (T, error)) (T, error) {
	var zero T
	db, done, err := env.DB()
	if err != nil {
		return zero, define.Errorf(define.CodeInternal, "%s", err.Error())
	}
	defer done()
	return f(db)
}

func limitsEditOps(env *app.Env) []app.Op {
	get := app.Query(env, "agent.limits.get", app.Entry("cmd:agent:limits-get", "tb limits get"),
		func(_ context.Context, in LimitKeyReq) (LimitKV, error) {
			if err := keyOK(in.Key); err != nil {
				return LimitKV{}, err
			}
			return withLimitsDB(env, func(db *store.DB) (LimitKV, error) {
				return LimitKV{Key: in.Key, Value: limits.Load(db.DB, db.Session).Get(in.Key)}, nil
			})
		},
		define.Doc("制限の今の値(tb limits get)"),
		define.Authz("cmd:agent:limits-get"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("GET /v1/limits/{key}"),
	)
	set := app.Command(env, "agent.limits.set", app.Cmd("cmd:agent:limits-set", "tb limits set"),
		func(_ context.Context, in LimitSetReq) (LimitKV, error) {
			v, err := limits.Norm(in.Key, in.Value)
			if err != nil {
				return LimitKV{}, define.Errorf(define.CodeInvalidArgument, "limits set: %s", err.Error())
			}
			return withLimitsDB(env, func(db *store.DB) (LimitKV, error) {
				return LimitKV{Key: in.Key, Value: v}, editLimits(db, []limits.KV{{K: in.Key, V: v}, {K: "mode", V: "custom"}})
			})
		},
		define.Doc("制限を書く(tb limits set。人だけ。mode は custom になる)"),
		define.Authz("cmd:agent:limits-set"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("PUT /v1/limits/{key}"),
	)
	unset := app.Command(env, "agent.limits.unset", app.Cmd("cmd:agent:limits-unset", "tb limits unset"),
		func(_ context.Context, in LimitKeyReq) (LimitKV, error) {
			if err := keyOK(in.Key); err != nil {
				return LimitKV{}, err
			}
			return withLimitsDB(env, func(db *store.DB) (LimitKV, error) {
				return LimitKV{Key: in.Key, Unset: true}, editLimits(db, []limits.KV{{K: in.Key, V: limits.Unset}, {K: "mode", V: "custom"}})
			})
		},
		define.Doc("制限を既定に戻す(tb limits unset。人だけ)"),
		define.Authz("cmd:agent:limits-unset"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("DELETE /v1/limits/{key}"),
	)
	mode := app.Command(env, "agent.limits.mode", app.Cmd("cmd:agent:limits-mode", "tb limits mode"),
		func(_ context.Context, in LimitModeReq) (LimitModeResult, error) {
			t, ok := limits.ModeTable(in.Mode)
			if !ok {
				return LimitModeResult{}, define.Errorf(define.CodeInvalidArgument, "limits mode: normal|lean|minimal のどれか: %s", in.Mode)
			}
			r := LimitModeResult{Mode: in.Mode, Values: []LimitKV{}}
			var kvs []limits.KV
			for _, k := range limits.ModeKeys {
				v := t[k]
				if v != limits.Unset {
					n, err := limits.Norm(k, v)
					if err != nil {
						return LimitModeResult{}, failed("モード表の値が不正です(%s=%s): %s", k, v, err.Error())
					}
					v = n
				}
				kvs = append(kvs, limits.KV{K: k, V: v})
				r.Values = append(r.Values, LimitKV{Key: k, Value: v, Unset: v == limits.Unset})
			}
			return withLimitsDB(env, func(db *store.DB) (LimitModeResult, error) {
				return r, editLimits(db, append(kvs, limits.KV{K: "mode", V: in.Mode}))
			})
		},
		define.Doc("制限をモード(normal / lean / minimal)の表の値にする(tb limits mode。人だけ)"),
		define.Authz("cmd:agent:limits-mode"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("POST /v1/limits/mode"),
	)
	watcher := app.Query(env, "agent.limits.watcher", app.Entry("cmd:agent:limits-watcher", "tb limits watcher-enabled"),
		func(_ context.Context, in WatcherReq) (WatcherResult, error) {
			if !reWatcher.MatchString(in.Name) {
				return WatcherResult{}, define.Errorf(define.CodeInvalidArgument, "limits watcher-enabled <見張りの名前>")
			}
			return withLimitsDB(env, func(db *store.DB) (WatcherResult, error) {
				return WatcherResult{Enabled: strings.Contains(" "+limits.Load(db.DB, db.Session).Get("watchers")+" ", " "+in.Name+" ")}, nil
			})
		},
		define.Doc("見張りが有効か(設定 limits の watchers にあるか。tb limits watcher-enabled)"),
		define.Authz("cmd:agent:limits-watcher"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("GET /v1/limits-watchers/{name}"),
	)
	check := app.Query(env, "agent.limits.check", app.Entry("cmd:agent:limits-check", "tb limits check"),
		func(_ context.Context, in LimitCheckReq) (LimitCheckResult, error) {
			switch in.What {
			case "running", "incident-open":
			default:
				return LimitCheckResult{}, define.Errorf(define.CodeInvalidArgument, "limits check: incident-open|running のどれか: %s", in.What)
			}
			return withLimitsDB(env, func(db *store.DB) (LimitCheckResult, error) { return checkLimits(db, in.What) })
		},
		define.Doc("agent を起こす前に上限を確かめる(running: 1 つ足せるか、incident-open: 障害 workspace を開けるか。超えるなら limit-exceeded)"),
		define.Authz("cmd:agent:limits-check"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("GET /v1/limits-check"),
	)
	return []app.Op{get, set, unset, mode, watcher, check}
}

// editLimits は limits_edit: 設定 limits を書き換える(TB_LIMITS でファイルを明示していればそのファイル、無ければこのセッションの行)。
func editLimits(db *store.DB, kvs []limits.KV) error {
	cur, src, has, readErr := config.LookupStrict(db.DB, db.Session, "limits")
	if readErr != "" { // 読めなかった本文を空とみなして書くと、今の設定が消える
		return failed("設定 limits を読めないため書き換えません(%s)", readErr)
	}
	if strings.HasPrefix(src, "example:") { // 例のファイル(既定値)は書き換えの元にしない
		cur, has = "", false
	}
	body := limits.EditBody(cur, has, kvs)
	info, _ := config.Info("limits")
	if f := os.Getenv(info.Env); f != "" {
		err := config.WriteFile(f, body)
		var sl *config.ErrSymlink
		if errors.As(err, &sl) {
			return failed("%s", sl.Error())
		}
		if err != nil {
			return define.Errorf(define.CodeInternal, "%s", err.Error())
		}
		return nil
	}
	if err := config.DBPut(db.DB, db.Session, "limits", body, "limits", false, ""); err != nil {
		return define.Errorf(define.CodeInternal, "%s", err.Error())
	}
	return nil
}

func checkLimits(db *store.DB, what string) (LimitCheckResult, error) {
	set := limits.Load(db.DB, db.Session)
	max, mlim := set.Max("max_running_agents")
	if what == "running" {
		if running, _, ok := Counts(db); ok { // 同期に失敗したら通す(起動側が失敗を報告する)
			if limits.Exceeds(running+1, max, mlim) {
				return LimitCheckResult{}, exceeded("動作中の agent が上限です(動作中 %d、上限 max_running_agents=%d)。何も作りません。 止める候補は tb agent-shed、上限を変えるのは人(tb limits set max_running_agents <数>)", running, max)
			}
		}
		return LimitCheckResult{Text: "ok"}, nil
	}
	n := len(strings.Fields(set.Get("incident_roles")))
	imax, ilim := set.Max("incident_max_open")
	running, _, ok := Counts(db)
	if !ok {
		return LimitCheckResult{}, failed("herdr agent list に失敗したため、動作中の agent の数を確かめられません")
	}
	if limits.Exceeds(running+n, max, mlim) {
		return LimitCheckResult{}, exceeded("障害 workspace を開けません(動作中 %d + 起動する役 %d > 上限 max_running_agents=%d)。何も作りません。 止める候補は tb agent-shed、起動する役を減らす・上限を変えるのは人(tb limits set incident_roles / max_running_agents)", running, n, max)
	}
	open, ok := OpenIncidents()
	if !ok {
		return LimitCheckResult{}, failed("herdr workspace list に失敗したため、開いている障害の数を確かめられません")
	}
	if ilim && open >= imax {
		return LimitCheckResult{}, exceeded("障害 workspace を開けません(開いている障害 %d、上限 incident_max_open=%d)。何も作りません。上限を変えるのは人(tb limits set incident_max_open)", open, imax)
	}
	return LimitCheckResult{Text: fmt.Sprintf("ok(動作中 %d + %d <= %s、障害 %d < %s)", running, n, limits.Show(max, mlim), open, limits.Show(imax, ilim))}, nil
}

// CheckLimit は tb が人だけの確かめより先にする値の確かめ(使い方の誤りは 2)。value が nil ならキーだけ。
func CheckLimit(key string, value *string) error {
	if value == nil {
		return keyOK(key)
	}
	if _, err := limits.Norm(key, *value); err != nil {
		return define.Errorf(define.CodeInvalidArgument, "limits set: %s", err.Error())
	}
	return nil
}

// ValidLimitMode は制限のモードの名前か(normal / lean / minimal)。
func ValidLimitMode(m string) bool { _, ok := limits.ModeTable(m); return ok }
