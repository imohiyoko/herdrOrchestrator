# ADR 0012: agent の親を多対多にし、子の承認待ち・質問は手の空いた親に回す

- 状態: Accepted(2026-12-02。人の依頼「親子関係を多対多にできるかな」「親で詰まる時が度々あるみたい」「推奨で対応していって」)
- 日付: 2026-12-02
- 関係するもの: ADR 0007(主体と 1 つの policy)、ADR 0008(アプリケーション API。段 1 の親の付け替え)、ADR 0010(眠らせる・起こす)、ADR 0011(役割の優先度)

## 要旨

- **困りごと**: 子 agent の親は `agents.spawned_by` の 1 列だけだった。子の承認待ち(`~child` で書いた `approve:` の権限)を決められるのはその 1 体だけで、親が作業中だと子は止まる。子の質問(`tb comment --kind question|blocked`)も、親が詰まっていると別の誰かに回る道が無かった。
- **決定**:
  1. 親は表 `agent_parents(子, 親)` で持ち、子 1 体に親が何体でも付く(PR #290 で入った土台)。`spawned_by` は「立てた親」として残す(spawn の上限・深さ・記録)。
  2. policy の関係 `~child` / `~parent` / `~sibling` / `~descendant` は **親のうち誰か** で当たる。`~descendant` は親が複数なら全部の道をたどる。
  3. 子の承認待ちと質問・止まった報告が N 分片付かないとき、`tb reminder parents`(scheduler から定期実行)が、親のうち **今 idle で、まだ届けていない 1 体** に知らせる。1 件につき 1 回 1 体。全員に届けたら `exhausted` で止め、あとは人と指揮役に任せる。
  4. 組織図(設定 `org`)の上司は 1 人のまま。`-> ~parent` は立てた親(外されていれば名前の順で最初の親)にする。
- **チケットの配分にロードバランサーは置かない**。`tb claim` は条件付きの UPDATE で 2 体が同じチケットを取らず、`tb reminder nudge --pool` は手の空いた agent にだけ優先度順で 1 件ずつ見せる。空いた agent が取りに行くこの形が、作業時間のばらつく LLM の agent に合っている。親が複数になっても変えるのは、承認と質問の届け先だけ。

## 状況(Context)

人の要望(2026-11-27): 1 体の子に親が複数、1 体の親に子が複数、という多対多にしたい。親で詰まることが度々ある。チケットの取得のタイミングで何とかなるはずだが、ロードバランサーを用意すべきか。

PR #290 で、表 `agent_parents`、`tb agent parent add|rm`、「親が全員止まったときだけ orphan」(`tb agent shed`)が入った。残りは権限と、詰まった親を避けて届ける仕組みだった。

## 分析(main 4fdf6cb、2026-12-02)

| 使い道 | 以前に見ていたもの | 親で詰まるか |
|---|---|---|
| policy の `~child` / `~parent` / `~sibling` / `~descendant` | `spawned_by`(1 体) | 詰まる。承認できる親が 1 体 |
| 承認待ちの知らせ(`approval-pending`) | 決められる agent 全員に 1 回だけ。使用中なら送らず、後から送り直さない | 詰まる。そのとき全員が作業中なら誰にも届かない |
| 報告の配送(`tb report`) | 指揮役(設定 `projects`)に送り、`spawned_by` を添える | 指揮役が詰まると止まる |
| orphan(`tb agent shed`) | `agent_parents`(PR #290) | 詰まらない |
| spawn の上限・深さ | `spawned_by` | 関係ない(立てた親で数える) |
| 組織図 `-> ~parent` | `spawned_by` | 関係ない(上司は 1 人) |

## 決定(Decision)

### 1. 親のうち誰か

`internal/approval` の `Judge.parentsOf` が子の親を `agent_parents` から読む。子の行が 1 つも無いとき(表の無い古い DB、表より前に台帳へ入った行)は `spawned_by` だけを親とみなす。

| 関係 | 当たる条件 |
|---|---|
| `a ~child b` | a が b の親のどれか |
| `a ~parent b` | b が a の親のどれか |
| `a ~sibling b` | a と b が親を 1 体でも共有する(a ≠ b) |
| `a ~descendant b` | b から親を上へたどる道のどれかで a に着く(輪は止める。16 段まで) |

権限は広がる向きの変更になる。親を足すのは人か、policy で `agent:parent:<子>` を allow された agent だけ(PR #290)なので、広げるのは人の判断のうちに収まる。

### 2. 手の空いた親に回す(`tb reminder parents`)

```
tb reminder parents [--dry-run] [--after-min N(既定 10。TB_PARENT_FOLLOWUP_MIN)] [--json]
```

- 対象:
  - 承認待ち(`requests` の承認待ち)のうち、依頼者に親がいて、N 分以上決まっていないもの。届け先は親のうち、その承認を決められる(policy の `approve:<操作>` に当たる)者だけ
  - 質問・止まった報告(`comments` の `question` / `blocked`)のうち、片付いておらず(resolved でない)、タスクが閉じておらず、子に後から `tb send` の `answer` / `info` が届いておらず(催促と新しい仕事の `task` は答えに数えない)、N 分以上たったもの。届け先は親全員
- 届けた者: `messages` に `sent` で残っている宛先(`parent-followup`、最初の `approval-pending`、報告の配送 `comment`)。同じ親に 2 度は送らない
- 1 回の実行で 1 件につき 1 体だけ、まだ届けていない親のうち herdr で `idle` / `done` の者に、名前の順で送る。手の空いた親がいなければ `skip`、全員に届けたら `exhausted`
- 送るのは人の端末か scheduler だけ(`cmd:reminder:parents`、既定 deny)。`--dry-run` は誰でも(`cmd:reminder:list`)
- 例: `scheduler/jobs/parent-followup.conf.example`(5 分ごと、10 分待つ)

結果の 1 行は `<Q-n|C-n> <子> <親> <sent|would|skip|exhausted> <理由>`。

### 3. 変えないもの

- 報告の最初の配送先は今の指揮役のまま。子の親に直接送ると、指揮役が子の状況を知らなくなる。親には N 分後に回す。
- 組織図の上司は 1 人のまま。上司が複数だと `~manager` / `~superior` が広がり、team の決め方(上司をたどる)も 1 つに決まらない。要るなら別の ADR で決める。
- spawn の上限(`spawn_max_per_parent`)と深さは立てた親で数える。

## 選ばなかった案

| 案 | 選ばなかった理由 |
|---|---|
| 承認待ち・質問を最初から親全員に送る | 全員が同じものを読み、手が止まる。先に決めた人以外は無駄になる |
| 専用のロードバランサー(配分役の agent か常駐のプロセス)を置き、チケットを上から割り振る | 空いた agent が取りに行く今の形で配分は足りている。割り振り役がまた詰まる所になる。重み付けやアカウントごとの上限が要るようになったら、チケットの選び方を `app/ticket` の 1 つの関数にまとめてから考える |
| 親を外したら `spawned_by` も消す | `spawned_by` は記録と上限に使う。今の親は `agent_parents` だけで持つ |

## 結果(Consequences)

- 良い: 1 体の親が作業中でも、ほかの親が子の承認と質問を拾える。どこまで回したかが `messages` に残り、`tb reminder parents --dry-run` で見える。
- 注意: 子の行が `agent_parents` に 1 つも無いと、`spawned_by` が親として残る(古い DB との互換)。権限の上で立てた親も外したいときは、policy で締める。
- 注意: 回すのは scheduler のジョブを置いたときだけ。置かなければ、以前どおり最初の知らせだけになる。
