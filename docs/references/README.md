# 参考にしているリポジトリ

設計や agent の進め方で参考にしている外のリポジトリの一覧。気になるリポジトリを見つけたら、ここに 1 行足しておく。
取り入れたものがあるときは、どこに何を入れて何を入れなかったかを `<名前>.md` に残す(あとで元を読み直すとき・元が変わったときの手がかりにする)。

| リポジトリ | 何か | ライセンス | 状態 | 取り入れたもの |
|---|---|---|---|---|
| [HikaruEgashira/ledger](https://github.com/HikaruEgashira/ledger) | 手元で常駐し、レビュー依頼・自分の PR・業務ツールの依頼を 1 つの台帳で受けて「自分の番」のものを処理し続ける agent(Bun / TypeScript、SQLite、launchd) | LICENSE ファイルなし。作者から真似してよいと了承済み(2026-12) | 一部取り入れ済み | [ledger.md](ledger.md) |
| [cursor/plugins の pstack](https://github.com/cursor/plugins/tree/main/pstack) | 1 件の仕事の質(目標の再述・実物での確認・人を待たない)を扱う Claude 向けの skill 群。ledger が文言を取り入れている元 | MIT, (c) 2026 Lauren Tan | 一部取り入れ済み(ledger 経由) | [ledger.md](ledger.md) |

## 足すときの決まり

- 「状態」は `候補`(まだ読んでいない)/ `読んだ`(取り入れるものなし)/ `一部取り入れ済み` のどれか。
- ライセンスを必ず書く。コピーレフト(GPL・AGPL など)や LICENSE ファイルの無いものは、作者の了承が無ければ考え方だけを借り、文言やコードは写さない。
- MIT・Apache などから文言やコードを写したときは、写した先にも出典と著作権表示を残す。
