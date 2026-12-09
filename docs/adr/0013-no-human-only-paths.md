# ADR 0013: 人だけの場所をなくし、人ができる操作はすべて policy で agent に渡せるようにする

- 状態: Accepted(2026-12-03。人の依頼「人間ができることは agent もできるように設定できるようにして欲しい」「人だけの場所ゼロにしてね」)
- 日付: 2026-12-03

## 要旨

- **困りごと**: コマンドの門(commands.tbl)と中の操作(ops.tbl)は policy で上書きできるが、コードの中に `who != "human"` で固定した確かめが残っていた。そのため、たとえば `tb agentset up` を agent に許しても、中の agent-new の置き場所(--pane)・親・タスクの指定で止まり、agent に agent セットや job を組ませられなかった。
- **決定**:
  1. コードに固定した「人だけ」の確かめを、すべて policy の操作 `human:<名前>` にする。既定の表(ops.tbl)は `human:* deny` で、今の振る舞いは変わらない
  2. `human:` の操作には、操作名を `human:` から書いた行だけが当たる(`* * = allow` や `agent:* * = allow` のような前からある広い行では開かない)
  3. 人は今までどおり常に通る

## 操作の一覧

| 操作 | 元の確かめ | 対象 |
|---|---|---|
| `human:agent-parent` | agent-new `--parent` | 作る agent |
| `human:agent-place` | agent-new / agent-revive の置き場所(--pane など) | 作る・戻す agent |
| `human:agent-task` | agent-new `--task` | 作る agent |
| `human:agent-killable` | agent-revive `--killable` | 戻す agent |
| `human:agent-stop-force` | agent-stop `--force` | 止める agent |
| `human:agent-protected` | protect の agent の agent-restart | agent |
| `human:role-change` | 自分の持つ役割・role:change を許される役割の書き換えと付け替え | 役割の名前(自分の付け替えは self) |
| `human:recipe-part` | 人だけの部品(risk が human-only) | 部品の名前 |
| `human:approve` | 人だけが決める承認待ち(spawn の凍結中・--all・deny の例外)と、途中で止まった L-<n> の片付け | 依頼者(自分の依頼は不可) |
| `human:approve-always` | 承認の `--always`(policy に allow の行を書く) | 依頼者 |
| `human:notify-ack` | notifier agent 以外の tb notify ack | * |
| `human:team-assign` | lead 以外の tb team assign | チーム |
| `human:recipe-cancel` | 依頼者以外の tb recipe cancel | 依頼者 |
| `human:alert-result` | 担当の解析役以外の tb alert-result | * |
| `human:approval-priority` | 依頼者以外の tb approval priority | 依頼者 |
| `human:proposal-resolve` | 設定役以外の tb proposal resolve | * |

これに加えて、前から policy で上書きできるもの(commands.tbl の既定 deny の行: `cmd:job:*`、`cmd:agentset:*`、`cmd:config:*`、`policy:*` など)を合わせると、人の端末だけで決まる操作は無くなる。Web UI は人としてログインする入口で、同じ操作は tb(アプリケーション API)から呼べる。

## 例: agent に agent セットと job を組ませる

```
# role-priority
builder = 50

# policy
@builder cmd:agentset:*      *  = allow
@builder cmd:job:*           *  = allow
@builder agent:new           *  = allow
@builder agent:stop          *  = allow
@builder agent:revive        *  = allow
@builder agent:parent        *  = allow
@builder human:agent-place   *  = allow
@builder human:agent-parent  *  = allow
@builder human:agent-task    *  = allow
@builder human:agent-killable * = allow
```

## 理由・注意

- 「人だけ」をコードに置くと、運用で緩めるたびにコードの変更になる(ADR 0006 の困りごとと同じ)。表と policy に寄せれば、緩めるのも締めるのも設定の 1 行で済む。
- `human:` の行を広い行と分けたのは、前から `@x * * = allow` を書いていた構成で、自分の権限を広げる操作(role-change・approve-always など)まで黙って開かないため。
- `human:role-change` と `human:approve-always` は、渡した agent が自分の権限を広げられる。渡すのは信頼する役割だけにし、対象を絞る。
- 承認待ち(L-<n>)になった agent-new / agent-revive の置き場所・親・タスク・killable は、承認後の実行にも残す(前は人だけが指定でき、承認待ちにならなかったので捨てていた)。

## 関連

- ADR 0006 / 0007: 段階と 1 つの policy。本 ADR は残っていた固定の確かめをそこに寄せる。
- ADR 0011: 主体は役割だけで、優先度で決める。`human:` の行も同じ決め方。
