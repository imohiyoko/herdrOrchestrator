# ledger との対応

[HikaruEgashira/ledger](https://github.com/HikaruEgashira/ledger)(2026-12-03 時点の main)から何を取り入れ、何を取り入れなかったかの記録。
ledger は「1 人の代わりに常駐して流れてくる仕事を片付ける agent」、herdrOrchestrator は「複数の agent を指揮官・チケット・承認でまとめる部品」で、根本の設計は違う。
取り入れるのは、どちらにも効く「1 件の仕事の進め方」と「人に何をいつ渡すか」の決まりを先にする。

ledger の進め方の文言の一部は [pstack](https://github.com/cursor/plugins/tree/main/pstack)(MIT, (c) 2026 Lauren Tan)由来で、ここでもその考え方を日本語に翻案して使っている。

## 取り入れたもの

| ledger | herdrOrchestrator | 変えたところ |
|---|---|---|
| `respond-tasks` の Progress todos(最初の todo を `目標:` で始める) | `roles/_common.md`「仕事の進め方」の 1 つめ | TaskCreate ではなく、最初の `tb comment --kind progress` に書く |
| `respond-tasks` の Done condition(自分の報告は証拠でない、読み戻す、measured / inferred / guess のラベル) | 同 2 つめ | `tb done` の前の確認に置き換えた |
| `policy.md` の「Any unknown is a closed gate」 | 同 3 つめ | |
| `respond-authored-prs` の ci_failed、Alerts の手順 3(原因の究明) | 同 4 つめ | AWS など個別の手順は外した |
| `human-decisions.md` の「取り消せる作業では人を待たない」「推奨を採用」 | 同 5 つめ | `tb approval check` の `ask` を、取り消せない操作と並ぶ「必ず聞く」条件にした(承認の規則は人が決めるので、そちらが優先) |
| `human-decisions.md` の Dispatch(閉じた問い、2〜4 案、`（推奨）`)と `policy.md` の human-only の理由 | 同 6 つめ | 理由コードは列挙せず文章にした。問いは `tb comment --kind question` で出す |
| `human-decisions.md` の Carrying out an answer | 同 7 つめ | |

## まだ取り入れていない候補

コードの変更が要るので、別に ADR と PR で検討する。

- **外からチケットを作る層を「アプリ」として登録する**(人の提案、2026-12-03): ledger は業務ツールごとに `skills/sources/<name>/SOURCE.md` を置き、「集め方(Collect)」と「返し方(Act)」を書く。同期の run は読むだけで、項目を URL で冪等に台帳へ upsert し、まだ誰も判断していない項目は `triage` で入れて worker が判断する。ディレクトリを足せば別のツールも同じ台帳・queue・判断の流れに乗る。
  herdr では、チームの受付(ADR 0004 の `intake`)の手前に「取り込み元(source)」を登録できるようにし、取り込み役の agent には読み取りとチケット作成(受付への upsert)だけを grants で渡す(ADR 0005 / 0007)形が考えられる。source ごとに「どのチームの受付に入れるか」「何を `triage` で入れるか」「返事をどこまで下書きに留めるか」を決める。ADR を起こしてから入れる。
- **ボール(誰の番か)をチケットに持たせる**: ledger は各項目を「自分の番 / 相手の番(期限つき)/ 人の判断待ち / 完了」で管理し、相手の番には `--follow-up` の期限を必ず付けて、期限が来たら queue がもう一度起こす。tb のチケットの状態と期限(`--due`、ADR 0003 のイベントと規則)に「相手待ちの再確認の期限」を足せば近いことができる。
- **人への問いを選択式にして Web UI で答える**: ledger の decide 画面は問いと 2〜4 案をボタンで出し、答えをその件の指示として worker に戻す。`dispatch` は推奨案の印か「推奨できない理由」が無いと拒む。tb の `question` を構造化(案・推奨)し、Web UI に回答の画面を足す形が考えられる。
- **人の答えを蓄積して次の判断に使う**: ledger は人の過去の答えを一般化して `logs/decision-memory.md` に貯め、同じ種類の問いは人に聞かずにその規則で決める(どの規則を使ったかを書く)。
- **判断を SHA に結びつける**: レビューの判断を base / head の SHA に固定し、head・CI・スレッドが変わったら判断を無効にする。PR を扱う役割(gate など)の決まりに入れられる。
- **完了を「マージ」ではなく「リリースして監視を通った」にする**: ledger の delivery lifecycle。herdr の範囲を超えるので、使う側の役割の文面で決める話。
- **doctor の原因一覧**: ledger の `skills/doctor/references/causes.md` のように、止まったときのよくある原因と直し方を一覧にしておく。`setup/check.sh` の出力から引けるようにすると良い。

## 取り入れなかったもの

- 業務ツール(Slack・Jira)を MCP でつなぐ `skills/sources/<name>/SOURCE.md`: herdr は外のツールとの同期を持たない。
- launchd での常駐と同期(herdr にはすでに scheduler がある)、Bun / TypeScript の実装そのもの。
- 1 人の名前で外へ返信する規則(`for` 付き task、keyword で拾った task の扱い): herdr の agent は人の名前で外に出ない前提。
