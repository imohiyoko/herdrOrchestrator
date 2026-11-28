package job

// Web UI がジョブの「実際に効く設定」と次に動く時刻を出すときの部品(ADR 0008)。中身は internal/sched。

import (
	"time"

	"github.com/imohiyoko/herdrorchestrator/internal/sched"
)

type (
	// SchedEnv はジョブの定義と上書き設定の置き場(scheduler の show と同じ読み方をする)。
	SchedEnv = sched.Env
	// SchedDie は scheduler の断り(Msg は scheduler の文言)。
	SchedDie = sched.Die
)

// HMS は HH:MM[:SS] を 0 時からの秒にする(end なら終わりの秒)。
func HMS(s string, end bool) (int, error) { return sched.HMS(s, end) }

// DaysToNums は曜日の指定を数にする(読めなければ断り)。
func DaysToNums(job, days string) ([]int, error) { return sched.DaysToNums(job, days) }

// ParseAt は 1 回だけのジョブの日時(AT)を loc で読む。
func ParseAt(at string, loc *time.Location) (time.Time, error) { return sched.ParseAt(at, loc) }
