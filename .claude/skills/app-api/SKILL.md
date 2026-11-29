---
name: app-api
description: tb のコマンドや Web UI の画面の中身を作る・直す・移すときに使う。中身はアプリケーション API(internal/app)の操作に置き、tb と Web UI は引数を読んで操作を呼ぶだけにする決まり(ADR 0008)と、操作の書き方・門(権限)・エラーと終了コード・登録・テストの手順を扱う。
---

# アプリケーション API の操作の作り方(ADR 0008)

tb(`internal/tbcli`)、Web UI(`internal/webui`)、agent セット(`internal/agentset`)は **入口** で、中身は持たない。
中身(DB を読む・書く、herdr を呼ぶ、権限を判定する)は `internal/app/<サービス>` の **操作**(`app.Op`)に置き、入口はそれを呼ぶ。
コマンドの名前の決まりは `tb-command-naming`、テストの置き方は `testing` スキル。詳しい理由は `docs/adr/0008-application-api-under-tb-and-webui.md`。

## 層の決まり(テストで固定)

- 入口が import してよいのは `internal/app/...`、`internal/kernel/env`、`internal/kernel/identity`、`internal/agentset` だけ。`internal/kernel/store`・`perms`・`jv`・`util`・`config` などを入口から直接使わない
- 違反は `cmd/herdrctl/layers_test.go` の `TestLayers` が `違反: …` で落とす。許可リストは無い(段 5 で消した)。足さない
- 入口から kernel の部品が要るときは、`internal/app` に **薄い口**(型の別名・そのまま渡す関数)を足す。今ある口:
  - `app/store.go`(`app.DB`・`OpenDB`・`OpenRO`・`Each`・`QuoteSQL`)
  - `app/rowfmt/jv.go`(JSON の値と出力)
  - `app/approval/gate.go`(入口の門・人だけの確かめ・`Glob`)
  - `app/config/entry.go`(設定の読み書き)
  - `app/ticket/entry.go`・`app/job/sched.go`・`app/approval/entry.go`・`app/message/entry.go`
  - 新しく足す前に、まずここを探す
- SQL は API の側(`internal/app` とその下の kernel)にだけ書く

## 操作を足す手順

1. **サービスのパッケージ** `internal/app/<サービス>/` に、入力・結果の型と `Ops(env *app.Env) []app.Op` を書く(例: `internal/app/herdr/herdr.go`)

   ```go
   type CloseReq struct {
   	ID   string `api:"id,path"`
   	Self string `api:"self,optional"`
   }

   type Result struct {
   	Text    string       `api:"text" json:"text"`
   	Pending *app.Pending `api:"pending,optional" json:"pending,omitempty"`
   }

   func (r *Result) SetPending(p *app.Pending) { r.Pending = p } // 結果の型には必ず付ける

   func Ops(env *app.Env) []app.Op {
   	return []app.Op{app.Command(env, "herdr.pane.close", app.Entry("cmd:herdr:pane-close", "tb herdr pane close"),
   		func(_ context.Context, in CloseReq) (Result, error) { /* 中身 */ },
   		define.Doc("pane を閉じる(tb herdr pane close)"),
   		define.Authz("cmd:herdr:pane-close"),
   		define.Expose(define.Internal, define.REST),
   		define.HTTP("POST /v1/herdr/panes/{id}/close"),
   	)}
   }
   ```

2. **名前**:
   - 操作名は `<サービス>.<対象>.<動詞>`(`ticket.move`、`herdr.workspace.list`)
   - 読むだけなら `app.Query`、書くなら `app.Command`
   - HTTP は読むのが `GET`、書くのが `POST`。道は `/v1/<サービス>/...`
3. **門(第 3 引数)と `define.Authz`**:
   - `define.Authz` には、`taskboard/perms/commands.tbl` のそのコマンドの操作名(`cmd:<サービス>:<動詞>`)をそのまま書く。表に無い名前は Authorizer が拒否する(fail-closed)
   - 表の場所が `entry` の行は `app.Entry(op, "tb <語...>")`。ask は承認待ち(Q-n)、deny は tb と同じ文言と記録になる
   - 場所が `inner` の行(中で人だけにする)で、分かれ道が無いものは `app.Cmd(op, "tb <語...>")`
   - 入力によって人だけにする範囲が変わる `inner` の操作(`--dry-run` は agent も可、など)は、一律に `app.Cmd` で包まない(ハンドラーより前に人だけになり、agent の dry-run まで断る)。門の関数で入力を見て `app.Entry` と `app.Cmd` を選ぶ。例は `internal/app/reminder/list.go` の `nudgeGate`(`DryRun` なら `app.Entry("cmd:reminder:list", ...)`、それ以外は `app.Cmd("cmd:reminder:nudge", ...)`)と、`internal/app/job/job.go` の `job.set`(`How` が `edit` のときだけ `cmd:job:edit` で判定)
   - 読むだけで誰が呼んでもよいものは、何もしない門 `pass := func(context.Context, *app.Env, string, any) app.Decision { return app.Decision{} }`
   - 中で別の権限(`agent:<op>:<名前>` など)を見るなら、ハンドラーの中で判定する
   - 主体は門に渡る `who`(`app.Who(principal)`)だけで決める。`HERDR_PANE_ID` や `perms.HumanPane()` を API の中で見ない(Web UI は pane の外から agent として呼ぶことがある)
4. **エラー**: `*define.Error` で返す。tb の終了コードは入口の `appErr`(`internal/tbcli/app.go`)が決める

   | 返すもの | tb の終了コード |
   | --- | --- |
   | `define.CodeInvalidArgument` | 2(使い方の誤り) |
   | `define.CodeFailedPrecondition` / ほか | 1 |
   | `define.CodeUnauthenticated` | 3 |
   | `CodePermissionDenied` + `app.ReasonApprovalRequired` | 20 |
   | `Reasons` に `agent.ExitReasons` の理由(例 `agent.ReasonHerdrUnavailable`) | その表の値(herdr を呼べない = 11 など) |

   `define.Error` に `WithReasons` は無いので、`&define.Error{Code: ..., Message: ..., Reasons: []string{...}}` と書く
5. **登録**: `internal/app/server/server.go` の `ops = append(ops, app<サービス>.Ops(env)...)` に足す。足し忘れると入口からの `Call` が「無い操作」になる
6. **出力の形**:
   - tb と同じ文字列を出すコマンドは、結果に `Text` を持たせて入口がそのまま出す(文言を API に置き、入口で組み立て直さない)
   - Web UI が項目として使うものは、型のある項目にする
   - CLI の形のまま大きいサービス(conv など)は、引数を丸ごと渡す操作(`<サービス>.run`)で包んでよい。入口は `callAppCLI` で呼ぶ(人の決定)

## 入口から呼ぶ

- **tb**:
  - `internal/tbcli/<サービス>.go` で引数を読み、入力の型に詰めて呼ぶ。中で SQL を書かない
    - 呼び手の主体で呼ぶなら `callApp(db, "tb <語...>", op, in, &out)`(pane から agent・system・人を決める)
    - 人として呼ぶなら `callAppW(db, app.Human(), stderr, op, in, &out)`
    - `*define.Error` のまま受けたいなら `callAppRaw`
  - 結果に `Pending` があれば `pendingExit(w, r.Pending)`(終了コード 20)
  - 動詞の表は `internal/tbcli/services.go` と、各ファイルの `service{...}`
- **Web UI**: `internal/webui/app.go` の `server.New(appEnv(sess))` で作ったクライアントで `c.Call(ctx, app.Human(), op, in, &res)`。承認待ちは `res.Pending` を画面に出す
- tb の入口は `Run` で `perms.Gate`(commands.tbl の entry の行)を先に判定している。そのため tb が作る `app.Env` は `EntryChecked: true` で、`app.Entry` は二重に判定しない
  - Authorizer は移した動詞で deny をもう一度見るが、結果は同じ
  - tb の `perms.Gate` を外せるのは、entry の行がすべて API の操作になり、ask の積み込みと allow / deny の記録を API の側だけでするようになってから

## 移すとき(既存のコマンドを API に)

- 1 つのサービスを 1 つの PR で移す。tb の見た目(文言・終了コード・標準出力と標準エラーの分け方)は変えない。taskboard のテストがそのまま通ることで確かめる
- 移して使われなくなった tb 側の関数は、同じ PR で消す
- PR ごとに ADR 0008 の「段 2 で入れたもの」に 1 行足す(何を API に移したか、何を残したか)

## テスト

- **操作のテスト**: `internal/app/server/<サービス>_test.go`
  - `fixture(t, "")` で環境と DB を作り、`callOp[結果の型](t, env, app.Human()/app.Agent("w1"), "<操作名>", 入力)` で呼ぶ
  - 人と agent の両方で、権限(deny・承認待ち)とエラーの Code を確かめる
- **tb の見た目**: `taskboard/test/cases/` のケース(`testing` スキル)
- **流すもの**:

  ```bash
  go build -o /tmp/herdrctl ./cmd/herdrctl
  go vet ./cmd/... ./internal/...
  go test ./internal/... ./cmd/...            # TestLayers も入る
  TB_HERDRCTL=/tmp/herdrctl bash taskboard/test/run.sh -j 8
  WEBUI_HERDRCTL=/tmp/herdrctl TB_HERDRCTL=/tmp/herdrctl bash webui/tests/run.sh   # Web UI を触ったとき
  ```

## やってはいけないこと

- 入口(tbcli・webui・agentset)に SQL を書く、kernel を直接 import する
- 層の検査を通すために許可リストや例外を足す
- API の中で pane や環境変数から主体を決める
- `define.Authz` に commands.tbl に無い名前を書く、commands.tbl に行を足さずにコマンドを足す
- 操作を足して `server.go` に登録しない
