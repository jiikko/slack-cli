# 008 (feat): メッセージの添付ファイルを出し、ファイルを落とせるようにする

起票日: 2026-12-09

## 概要

`history` / `thread` は、メッセージに付いた添付ファイル（`files`）を出さない。API の応答には入っているが、`Message` の型に欄が無く捨てている。
「この資料の 18 ページ目」のように添付を指す発言を読んでも、何が付いているか分からず、中身も取れない。

1. `history` / `thread` の出力に添付ファイルの一覧を出す（`-json` の `files`、TSV の `files` 列）
2. ファイル ID を渡すと、そのファイルを落とすサブコマンド `slack file` を足す

## 現状（2026-12-09 実測。業務のワークスペースのスレッドで、使い捨てのテストから API を直接呼んだ）

- `conversations.replies` の応答の発言に `files`（配列）がある。添付 2 つ（pptx 約 40MB・png 約 56KB）の発言で、各ファイルに
  `id` / `name` / `title` / `mimetype` / `filetype` / `pretty_type` / `size` / `mode`（`hosted`）/ `url_private` / `url_private_download` / `permalink` があった。発言には `upload: true` も付く
- `url_private` / `url_private_download` のホストは `files.slack.com`、パスは `/files-pri/<チームID>-<ファイルID>/…`。チーム ID は `auth.test` の `team_id` と一致した
- ファイルの取得（HEAD で測った。中身は落としていない）:
  - `https://files.slack.com/files-pri/…` に `d` cookie だけを付けると 200（`Content-Type` と `Content-Length` が `mimetype` / `size` と一致）。トークン（`Authorization: Bearer xoxc-…`）を足しても同じ
  - 同じパスをワークスペースのホスト（`https://<workspace>.slack.com/files-pri/…`）で頼むと、`files.slack.com` へのリダイレクトが返る（トークンの有無にかかわらず）
- `search.messages` の結果にも `files` が入る（同じ日に検索して確かめた。`reactions` は入らない。2026-12-04）

## 設計で決めること

### 安全の制約との関係（README「安全のための制約」1. ワークスペース限定）

今は接続先を `https://<workspace>.slack.com` の 1 ホストに固定し、リダイレクトは追わない。ファイルはワークスペースのホストでは取れず（`files.slack.com` へリダイレクトする）、
`files.slack.com` に `d` cookie を送るしかない。なので **ファイルの取得に限って `files.slack.com` を 2 つ目の接続先として許す**。広げ方は次の形に閉じる:

- `files.slack.com` へのリクエストは、ファイルを落とす 1 つの関数からだけ出す（`do` と同じく、HTTP を発行する場所を増やさない。配線の検査 `wiring_test.go` で 2 か所に固定する）
- 送るのは `d` cookie だけ。トークンは送らない（要らないことを測った）
- URL は利用者から受け取らない。利用者が渡すのはファイル ID で、URL は `files.info`（読み取りのメソッド。allowlist に足す）がワークスペースのホストから返した `url_private_download` を使う
- 使う前に URL を照合する: `https` / ホストが `files.slack.com` ちょうど / パスが `/files-pri/<auth.test の team_id>-<渡したファイル ID>/` で始まる / クエリ・userinfo・fragment が無い / パスに `..` や空の段が無い。
  外れたら資格情報を送らずに止める
- リダイレクトは追わない（今と同じ）

### 書き出し

- `slack file [-o <パス>] <ファイルID>`。`-o` を付けないと、カレントディレクトリに `ファイルID.拡張子`（拡張子は英数字だけ）の名前で書く。
  `-o <ディレクトリ>` ならその中に同じ名前で書く。`-o -` で stdout に書く（stdout が端末なら止める。中身に端末の制御の並びが入りうるため）
- Slack で付いた名前は使わない（設計の反証レビューの指摘: `CLAUDE.md`・`Makefile` のような、別の道具が読みに来る名前を他の利用者が付けられる）。
  元の名前は制御文字・書式の文字（U+202E など）を落として stderr に出す
- 既にあるファイルは上書きしない（使い方の誤りとして止める）。同じディレクトリに一時ファイルを作って書き、全部書けて大きさが `size` と一致したときだけ
  `os.Link` で名前を付ける（`os.Rename` は既にあるファイルを黙って置き換えるので使わない）。失敗したら一時ファイルを消す。Ctrl-C では残る（下の敵対レビュー 2 周目）
- `size` の欄が無いときは落とさない（0 バイトと区別する）
- 落とせるのは `mode` が `hosted` のものだけ（`external`（Google Drive など）・`tombstone`（削除済み）・`hidden_by_limit` は URL が無いか、別のサービス）
- 応答の `Content-Type` が HTML なのに `mimetype` が HTML でないときは、ログインページが返ったとみなして止める（セッション切れの案内）

## 受け入れ条件

- [x] `history` / `thread` の `-json` に `files` が出る（添付の無い発言には欄が無い）。出す欄は上の「現状」の 11 個
- [x] TSV で `-c` に `files` を足すと列が出る（`-c` を指定しないときの列には入れない）。`search` は実測で入るなら選べ、入らないなら reactions と同じく選べない
- [x] `slack file <ID>` で落とせる。大きさが `size` と一致しなければ失敗にして、書きかけを残さない
- [x] `files.slack.com` 以外・別のチームの ID・別のファイル ID の URL には、資格情報を送らずに止める（テストで固定）
- [x] HTTP を発行する場所は `do` とファイルを落とす関数の 2 か所だけ（`wiring_test.go`）
- [x] 名前の無害化・上書きしない・`-o -` をテストで固定
- [x] help・README（コマンドの表・安全のための制約・使える API の一覧）を更新する

## 進捗

- 2026-12-09 起票（利用者の「slack-cli に添付の取得を足す issue を書いて対応して」から）
- 2026-12-09 設計の反証レビュー（opus 1 体。codex は使わない）: 採用 — 配線の検査が別のクライアント（`c.fileHTTP`）の Do を数えない（P1）/
  上書きの確認から名前を付けるまでの TOCTOU（`os.Link` に）/ 他の人が付けた名前をカレントディレクトリに置く（ID.拡張子に）/ `%2F` を
  デコードした後の文字列で見落とす（エスケープされた段で照合）/ `-o -` で確かめる前に流す（ヘッダを見てから書く）/ ワークスペースのホスト宛ての
  host-only の cookie を files.slack.com に送る（files.slack.com 宛てで選び直す）/ `size` が無いと 0 として成功する（`*int64`）/
  Ctrl-C で一時ファイルが残る / 表示する名前の書式の文字。未確認として残す — Slack Connect・Enterprise Grid でチーム ID が違う場合（止まる向き）
- 2026-12-09 実装（未コミット）: `Message.Files`・TSV の `files` 列（history / thread / search）・`files.info` を allowlist に・`slack file`
  （`internal/slack/file.go` の `fileDownloadURL` / `Session.DownloadFile`、`client.go` の `fetchFile`、`cmd/slack/file.go`）
- 2026-12-09 敵対レビュー 1 周目（opus 2 体: ①壊す ②素通りと退行。読み取りのみ）: ①は資格情報が files.slack.com の外へ届く経路・上書きの経路を
  作れなかった。採用して直した — テストが開発機の本物の設定で Slack に繋ぎうる（隔離した）/ `downloadToPath` の Link・一時ファイルの削除に
  テストが無い（ダウンロードを差し込める形にしてテスト）/ `do` と `fetchFile` の HTTP クライアントの取り違えが見えない（配線の検査で受け手を固定）/
  `fetchFile` の最後の照合・404・429・大文字の HTML・files.info が別の ID を返す・`/./`・`FilesText` の name と title にテストが無い /
  ハードリンクを作れない場所の案内 / `-o -` で端末に流す（止める）/ `signal.Reset` で外した main の後片付けを戻していない（戻す）
- 2026-12-09 変異検証（`mutate-verify-list`、14 本）: 13 本が赤。`io.LimitReader` を外す変異が緑（テストの応答が 4 バイトで、上限が無くても
  上限内に収まっていた）→ 応答を 8 バイトにして赤を確認。赤を確かめた変異: Link → Rename / 一時ファイルの削除を外す / 書き出す先の確認を外す /
  チーム ID の照合を外す / `.` の段の照合を外す / API 用の cookie を送る / `fetchFile` が API 用のクライアントを使う / `LimitReader` を外す /
  files.info の ID の照合を外す / 最後の照合を外す / mode の検査を外す / 元の名前を使う / Content-Length の照合を外す / HTML の判定を外す
- 2026-12-09 敵対レビュー 2 周目（opus 1 体）: 自前のシグナル処理（`signal.Reset` で main の後片付けを外し、一時ファイルを消して終了）が
  ①ライブラリの closing の守りを素通りし、後片付けの最中に作られた Chrome の一時コピーが残りうる（P2）②テストも変異も無い（P2）③外す・戻す間にシグナルを
  落とす窓がある ④終了コードが競合する、の元になっていた → 自前の処理をやめ、Ctrl-C では `.part` が残る形にした（help・README に書いた。理由は
  `downloadToPath` のコメント）。`isTerminal` が /dev/null を端末と判定する（P3）→ /dev/null を除いた。`TestHTTPClientsOnlyFromNewHTTPClient` が
  `new(http.Client)`・`http.DefaultClient` を見ない（今のコードには無い）→ テストのコメントの範囲を「リテラルだけ」に直した
- 2026-12-09 敵対レビュー 3 周目（opus 1 体）: シグナル処理を外したこと・/dev/null の除外で新しく壊れたものは無し（資格情報の宛先・上書きの守りも
  そのまま）。採用 — 端末なら止める守りを外す変異（`isTerminal` が常に false）を落とすテストが無い（P2）→ 判定を `isTerminalInfo` に切り出して表のテストにし、
  常に false / 常に true の変異で赤を確認。受け入れ — Ctrl-C で `.part` がカレントディレクトリに残り、`git add -A` で commit されうる（P3）→
  help に「git の作業ツリーの中では -o で外を指す」を足した。ライブラリの後片付けの一覧に任意のパスを登録できるようになったら再評価する
- 2026-12-09 実物で確認: `slack thread -c ts,files` で添付の名前と ID が出た。`slack file -o <dir>/ <ID>` で PNG（56531 バイト、権限 0600）を落とせ、
  同じコマンドをもう一度打つと「既にあります」で rc=2（Slack に問い合わせる前に止まる）。`.part` は残らなかった

## 完了の記録

- 完了の commit: `feat(files): 発言の添付ファイルを出し、slack file で落とせるようにする`（後から `docs(file): シグナル処理を採らない理由の出典に issue 番号を書く`）
- 受け入れ条件を 2026-12-15 に main の実装と照らした:
  - `files` の欄: `internal/slack/types.go` の `Message.Files`（`omitempty`）と `File` の 11 個の欄
  - TSV の列: `cmd/slack/columns.go` の `messageColumns` の `files` 列（指定しないときの列 `datetime,channel,user,text` には無い）。`searchColumns` は `reactions` だけを外すので、search でも選べる
  - 大きさ: `internal/slack/client.go` の `fetchFile` が Content-Length と `size` の食い違いで止め、`cmd/slack/file.go` の `downloadToPath` が一時ファイルを消す（`TestDownloadToPath`）
  - 資格情報を送らずに止める: `internal/slack/file_test.go` の `TestFileDownloadURL`・`TestDownloadFileRejectsBeforeSending`・`TestFileInfoRejectsOtherFile`
  - HTTP を発行する場所: `internal/slack/wiring_test.go` の `TestOnlyDoIssuesHTTPRequests`（`do` と `fetchFile` だけ）
  - 名前の無害化・上書きしない・`-o -`: `cmd/slack/file_test.go` の `TestDisplayName`・`TestDefaultFileName`・`TestDownloadToPathDoesNotOverwrite`・`TestFileRefusesExistingTargetBeforeConnecting`・`TestIsTerminalInfo`、
    `internal/slack/file_test.go` の `TestDownloadFileRejectsBadResponses`（確かめる前に 1 バイトも書かない）。
    `-o -` で stdout に中身が流れることそのものを通しで確かめるテストは無い（端末なら止める判定と、書き始める前の確認を固めている）
  - help・README: `cmd/slack/file.go` の `fileHelp`、README のコマンドの表（`files.info` の列を含む）と「安全のための制約」の 1.（files.slack.com の例外）
