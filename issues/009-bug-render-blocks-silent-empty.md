# 009 (bug): blocks を読めないとき、renderBlocks が警告を出さずに空の本文にする

起票日: 2026-12-15

## 概要

`internal/slack/blocks.go` の `renderBlocks` は、`blocks` を `[]block` として読めないとき（`json.Unmarshal` の失敗）に `""` を返し、警告も出さない。
`blocks` は外側の応答を読んだ時点で妥当な JSON なので、失敗するのは形が想定と違うとき（配列でない・`type` が文字列でない など）。
読めなかったことと「本文が空」を区別できないので、Slack 側の形が変わって読めなくなっても、空の本文が出るだけで気づけない。

## 詳細

呼び出し元は 2 つ（2026-12-15 に `git grep -n 'renderBlocks('` で数えた。テストを除く）。

| 呼び出し元 | 読めないときに出るもの |
|---|---|
| `internal/slack/types.go`:`Message.UnmarshalJSON`（bot の発言だけ） | `BlocksText` が空になり、`FullText` が `text` に戻る。`text` は通知用の要約しか入っていないことがある（同じファイルのコメントの 2026-11-24 の実測）ので、本文の大半が欠けたまま出る |
| `internal/slack/scheduled.go`:`ScheduledMessages`（予約投稿） | 下書きには `text` の欄が無い（2026-12-14 実測）ので、戻る先が無い。本文が空の予約として出る |

- 読めた blocks の中に知らない種類があっても、`renderBlock` の `default` が `[<type>]` を出すので、こちらは見える。黙るのは `blocks` の形が想定と違うときだけ
- 添付だけの予約など、`blocks` が空・無い場合に `""` を返すのは正しい。直すのは「あるのに読めない」場合だけ
- 再現の実例は持っていない（今の Slack の応答で読めなかったことは観測していない）

## 対応方針

- 読めなかったことを呼び出し元へ伝える。ただし `Message.UnmarshalJSON` は error を返せない（返すと bot の発言 1 件のために history / search の一覧全体の解析が落ちる。
  `84b4319 fix(slack): history の channel が文字列のメッセージで解析が落ちるのを直す` で避けた形）。
  また UnmarshalJSON には警告を書く先（io.Writer）が無い。なので `renderBlocks` は読めなかった印を返し、`Message` / `ScheduledMessage` に印を持たせて cmd が警告する形にする
  - 印の欄は `-json` の形を変えないよう `json:"-"` か `omitempty` にする（README の `-json` の出力の節）
  - `internal/slack` は stderr に直接は書かないが、注入した io.Writer に知らせる前例はある（`ChannelCache` の `notify`・`RetryBudget` の `notify`）。
    `ScheduledMessages` の側はこの形で知らせてもよい
- 1 件ごとに警告すると、一覧の全件が読めないときに溢れるので、件数をまとめて 1 行で出す（`~/.claude/rules/warn-log-on-unexpected-behavior.md`）
- テスト: 読めない blocks を返す fake で、警告が出ること・本文の扱い（history は `text` に戻る、予約投稿は空）を固める。実装から警告をわざと消して、テストが落ちることを確かめる

## 関連ファイル

- `internal/slack/blocks.go`（`renderBlocks`）
- `internal/slack/types.go`（`Message.UnmarshalJSON`・`FullText`）
- `internal/slack/scheduled.go`（`ScheduledMessages`）

## 進捗

- [ ] 未着手
