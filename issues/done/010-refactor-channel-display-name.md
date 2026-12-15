# 010 (refactor): チャンネル名に `#` を付ける規則が 3 か所にある

起票日: 2026-12-15

## 概要

チャンネルの表示名を `#<name>` にする規則が、cmd の 3 か所に別々に書かれている。名前が無いときの扱いも、場所ごとに違う。
1 つの関数にまとめるかを決める。

## 詳細（2026-12-15 に `git grep -n '"#" *+'` で数えた）

| 場所 | 名前があるとき | 名前が無いとき |
|---|---|---|
| `cmd/slack/columns.go`:`messageColumns` の `channel` 列（search / history / thread） | `#<name>` | チャンネル ID、それも無ければ `ChannelID` |
| `cmd/slack/columns.go`:`channelColumns` の `name` 列（channels） | `#<name>` | `#` だけ（空の名前のまま `#` を付ける） |
| `cmd/slack/scheduled_messages.go`:`channelLabel`（scheduled-messages） | `#<name>` | 自分との DM は「DM（自分）」、ほかの DM は `DM <相手のユーザー ID>`、それ以外は ID |

- `#` を付ける規則を変える（例: グループ DM の `mpdm-…` を `#` で出さない）と、3 か所を同じに直すことになる
- グループ DM（mpdm）が `#mpdm-…` と出ることは、Slack が mpdm に `name` を付けるという前提からの推定で、実測していない

## 対応方針（未決）

- まとめる場合: `#` を付ける・名前が無いときに ID へ戻る、までを 1 つの関数にし、3 か所から呼ぶ。
  DM の扱い（「DM（自分）」）は予約投稿の宛先だけの規則なので、`channelLabel` に残す
  - `channels` の `name` 列は、名前が空のときに `#` だけを出す今の挙動が変わる（ID へ戻るなら挙動の変更として扱い、テストを足す）
- まとめない場合: 3 か所とも 1 文字の前置きで、表示の文脈（一覧の列・発言の列・予約の宛先）ごとに別々に変えうる、という理由をコメントに残す
- 3 か所とも 1 文字の前置きなので、まとめても複雑性はほとんど下がらない（`~/.claude/rules/verify-design-intent-before-refactor.md` の「行数分割はリファクタではない」）。
  `channels` の一覧で名前が空になる実例も無い。今のところ「まとめない」の方が本命
- 着手の目安: `#` の規則か、名前が無いときの扱いを変えたくなったとき

## 関連ファイル

- `cmd/slack/columns.go`（`messageColumns`・`channelColumns`）
- `cmd/slack/scheduled_messages.go`（`channelLabel`）

## 進捗

- [x] 2026-12-15 決定: まとめない（上の対応方針の判断の材料どおり）。3 か所とも 1 文字の前置きで、まとめても複雑性は下がらず、
  名前が無いときの扱いは表示の文脈（発言の列・チャンネル一覧・予約の宛先）ごとに違う。`channels` で名前が空になる実例も無い
- [x] 理由をコードに残した: `cmd/slack/columns.go` の `messageColumns` の `channel` 列と、`cmd/slack/scheduled_messages.go` の `channelLabel` の直前のコメント
- 再評価する条件: `#` の規則か、名前が無いときの扱いを変えたくなったとき（グループ DM の `mpdm-…` の出し方を変えるなど）。そのときは 3 か所を見る
- 関係するが範囲の外: 予約投稿の DM の相手が `DM U…` と ID で出る。名前を出すには `users.info` を引く。history の `user` 列も ID で出ているので、
  名前を引くかは CLI 全体の話として別に決める
