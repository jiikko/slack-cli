#!/usr/bin/env python3
"""安全装置の変異検証（mutation check）。

このリポジトリの「安全装置」— ワークスペース限定 / 読み取り専用 allowlist /
資格情報を残さない後始末 / 出力の無害化 — は、テストが**実際に効いている**ことまで
確かめないと「在るだけ」になる。green は「正しい」ではなく「その書き方では壊せなかった」。

このスクリプトは、各安全装置を壊す変異を 1 つずつ当てて、対象テストが red になることを
確かめる。安全装置やそのテストを触ったら実行すること。

    python3 scripts/mutation_check.py          # 全件
    python3 scripts/mutation_check.py --list   # 変異の一覧だけ表示

判定は 4 値で出す（2 値に丸めない）:
  red         期待どおりテストが落ちた = そのテストは効いている
  GREEN       変異したのにテストが緑 = **テストが何も守っていない**（要修正）
  build-error 変異でコンパイルが通らなかった = 判定不能（変異の書き方を直す）
  not-applied 置換対象が見つからない / 1 箇所でない = 判定不能（実装が動いた）

手順として次を必ず通す（どれを飛ばしても誤診する）:
  1. 変異前後でファイルが実際に変わったことを確認する（当たっていない緑を防ぐ）
  2. go build が通ることを確認する（ビルド不能の緑を「検知できなかった」と誤読しない）
  3. 対象テストを名指しで実行し、「--- FAIL: <テスト名>」の有無で判定する
     （rc だけ・件数だけでは「1 本も走らなかった」と区別できない）
  4. 作業ツリーは触らず、リポジトリのコピーに対して変異を当てる

🚨 **red は「その変異でそのテストが落ちた」以上のことを意味しない。**
どの assert が落ちたかまでは見ていないので、「seam を消す正当な整理」のような
挙動中立の変更も red になりうる。red を「そのガードが効いている証拠」として読むなら、
少なくとも 1 度は `-v` で**意図した assert が落ちているか**を目視すること。

## 意図的に載せていない変異（等価変異と判定したもの）

後始末（openVerifiedChild / RunAllCleanups）の等価変異の記録は chromecookie の mutation_check.py へ移した。

## 過去にこのスクリプトが見つけたテストの弱さ（再発防止のため記録）

- `TestTokenGoesInBodyNotURL` が URL の **Host しか見ておらず**、token をクエリ文字列に
  載せる変異を素通しした → 完全な URL を記録して検査するよう修正
- `TestCookieHostMatches` の fixture が弱く、ドット境界を無視した **素の suffix 比較**でも
  全ケース通った → `slack.com` / `ack.com` / `lpha.slack.com` を追加
"""
import argparse
import json
import os
import shutil
import subprocess
import sys
import tempfile

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
MUTATIONS = [
    # (名前, ファイル, 置換前, 置換後, テスト対象パッケージ, 期待して red になるテスト名)
    #
    # Cookie の復号・作業領域の後始末・エラーの分類の変異は chromecookie へ移した
    # (github.com/jiikko/dotfiles の src/chromecookie/mutation_check.py)。ここは slack-cli に残るコードだけ。
    ('allowlist の実行時ガードを外す', 'internal/slack/client.go', '\tif !isAllowed(m.name) {', '\tif false {', './internal/slack/', 'TestDoRejectsMethodOutsideAllowlist'),
    ('ワークスペース一致の判定を常に真にする', 'internal/slack/resolve.go', '\t\t\tif domain == ws {', '\t\t\tif true {', './internal/slack/', 'TestResolveRejectsMismatchedWorkspace'),
    ('明示指定トークンを検証せず採用する（tokensFor をすり抜け）', 'internal/slack/resolve.go', '\tif t := strings.TrimSpace(cfg.Token); t != "" {\n\t\treturn []string{t}, nil\n\t}', '\tif t := strings.TrimSpace(cfg.Token); t != "" && false {\n\t\treturn []string{t}, nil\n\t}', './internal/slack/', 'TestExplicitTokenIsStillVerified'),
    ('token をボディでなく URL に載せる', 'internal/slack/client.go', '\tendpoint := &url.URL{Scheme: "https", Host: c.host, Path: "/api/" + m.name}', '\tendpoint := &url.URL{Scheme: "https", Host: c.host, Path: "/api/" + m.name, RawQuery: "token=" + c.token}', './internal/slack/', 'TestTokenGoesInBodyNotURL'),
    ('token を URL に載せる（漏えい検査側）', 'internal/slack/client.go', '\tendpoint := &url.URL{Scheme: "https", Host: c.host, Path: "/api/" + m.name}', '\tendpoint := &url.URL{Scheme: "https", Host: c.host, Path: "/api/" + m.name, RawQuery: "token=" + c.token}', './internal/slack/', 'TestNoSecretsInStderrOrErrors'),
    ('リダイレクト拒否を外す（既定の追従に戻す）', 'internal/slack/client.go', '\t\tCheckRedirect: func(req *http.Request, via []*http.Request) error {\n\t\t\treturn fmt.Errorf("API がリダイレクト（%s）を返しました。資格情報を送らずに中止します", req.URL.Redacted())\n\t\t},', '', './internal/slack/', 'TestRedirectsAreRefused'),
    ('Cookie に d 以外も載せる', 'internal/slack/client.go', '\treq.Header.Set("Cookie", "d="+c.cookie)', '\treq.Header.Set("Cookie", "d="+c.cookie+"; extra=1")', './internal/slack/', 'TestOnlyDCookieIsSent'),
    ('HTTP リクエストの発行を do 以外にも作る', 'internal/slack/client.go', 'func (c *Client) call(ctx context.Context, m Method, params url.Values, v any) (json.RawMessage, error) {', 'func (c *Client) call(ctx context.Context, m Method, params url.Values, v any) (json.RawMessage, error) {\n\tif false {\n\t\t_, _ = c.http.Do(nil)\n\t}', './internal/slack/', 'TestOnlyDoIssuesHTTPRequests'),
    ('main のシグナル後始末を外す', 'cmd/slack/main.go', '\tauth.InstallCleanupOnSignal()', '', './cmd/slack/', 'TestCleanupIsWiredInMain'),
    ('TSV の無害化をやめる', 'internal/output/output.go', '\t\t\tvs[j] = Sanitize(r.cols[c].Value(items[i]))', '\t\t\tvs[j] = r.cols[c].Value(items[i])', './internal/output/', 'TestRenderSanitizesCells'),
    ('ワークスペース名の正規化を常に最初の / で切る', 'internal/config/config.go', '\tif hadScheme || strings.Contains(strings.ToLower(s), ".slack.com") {', '\tif hadScheme || true {', './internal/config/', 'TestNormalizeWorkspace'),
    ('ワークスペース名の文字種検証を外す', 'internal/config/config.go', '\t\tdefault:\n\t\t\treturn fmt.Errorf("ワークスペース名に使えない文字が含まれています（英小文字・数字・ハイフンのみ）: %q", ws)', '\t\tdefault:', './internal/config/', 'TestValidateWorkspace'),
    ('設定キーの保存を取りこぼす（default_count を書かない）', 'internal/config/config.go', '\t\tfc.DefaultCount = n', '\t\t_ = n', './internal/config/', 'TestEveryKeyRoundTrips'),
    ('ページング打ち切りを無音で握り潰す（チャンネル）', 'internal/slack/api.go', '\treturn out, &TruncatedError{Method: MethodConversationsList.String(), Pages: maxPages, Count: len(out), Hint: truncHintChannels}', '\treturn out, nil', './internal/slack/', 'TestChannelsReportsTruncation'),
    ('打ち切りと「存在しない」を混同する', 'internal/slack/api.go', '\tif truncated {\n\t\t// 🚨 「見つからなかった」と「探しきれなかった」を混同しない。', '\tif truncated && false {\n\t\t// 🚨 「見つからなかった」と「探しきれなかった」を混同しない。', './internal/slack/', 'TestResolveChannelDistinguishesTruncationFromNotFound'),
    ('-json からチャンネルを落とす', 'internal/slack/types.go', '\tChannelID string `json:"channel_id,omitempty"`', '\tChannelID string `json:"-"`', './internal/slack/', 'TestHistoryFillsChannelID'),
    ('カラム誤りを実行時エラー(rc=1)にする', 'cmd/slack/columns.go', '\t\treturn nil, &config.UsageError{Msg: "エラー: " + err.Error()}', '\t\t_ = (*config.UsageError)(nil)\n\t\treturn nil, err', './cmd/slack/', 'TestParseColsReturnsUsageError'),
    ('名前解決で全ページ取得してから探す（429 を踏む形に戻す）', 'internal/slack/api.go', '\t\t\t\tfound = ch.ID\n\t\t\t\treturn false // 見つかったので以降のページは取らない', '\t\t\t\tfound = ch.ID', './internal/slack/', 'TestResolveChannelStopsAtFirstMatch'),
    ('③の掃除を main から外す（資格情報の経路でしか走らない形に戻す）', 'cmd/slack/main.go', '\tauth.SweepStaleTempDirs()', '', './cmd/slack/', 'TestCleanupIsWiredInMain'),
    ('③の掃除をサブコマンド分岐より後ろへ動かす（slack help で走らなくなる）', 'cmd/slack/main.go', '\tauth.SweepStaleTempDirs()\n\n\tif len(os.Args) < 2 {\n\t\tfmt.Fprint(os.Stderr, topUsage)\n\t\tos.Exit(2)\n\t}\n\n\tcmd := os.Args[1]\n\targs := os.Args[2:]\n\n\tvar err error\n\tswitch cmd {\n\tcase "search":\n', '\n\tif len(os.Args) < 2 {\n\t\tfmt.Fprint(os.Stderr, topUsage)\n\t\tos.Exit(2)\n\t}\n\n\tcmd := os.Args[1]\n\targs := os.Args[2:]\n\n\tvar err error\n\tswitch cmd {\n\tcase "search":\n\t\tauth.SweepStaleTempDirs()\n', './cmd/slack/', 'TestCleanupIsWiredInMain'),
    ('プロファイル固定時の探索範囲の案内をやめる', 'internal/slack/resolve.go', '\tif !fixed || len(profiles) == 0 {\n\t\treturn ""\n\t}', '\tif true || !fixed || len(profiles) == 0 {\n\t\treturn ""\n\t}', './internal/slack/', 'TestFailureTellsProfileScopeWhenFixed'),
    ('--help / フラグ誤りの出力を flag パッケージにも出させる（二重出力へ戻す）', 'cmd/slack/main.go', '\tfs.SetOutput(io.Discard)\n\tfs.Usage = func() {}', '\tfs.SetOutput(os.Stderr)\n\t_ = io.Discard\n\tfs.Usage = func() { fmt.Fprint(os.Stderr, "usage") }', './cmd/slack/', 'TestHelpIsPrintedOnce'),
    ('replies を 1 回で終わらせる（新しい側の返信が欠ける形へ戻す）', 'internal/slack/api.go', '\t\tvar hasMore bool\n', '\t\tif true {\n\t\t\treturn out, nil\n\t\t}\n\t\tvar hasMore bool\n', './internal/slack/', 'TestRepliesPagesUntilLimit'),
    ('history を 1 回で終わらせる', 'internal/slack/api.go', '\t\tvar hasMore bool\n', '\t\tif true {\n\t\t\treturn out, nil\n\t\t}\n\t\tvar hasMore bool\n', './internal/slack/', 'TestHistoryPagesUntilLimit'),
    ('短いページを最後のページと早合点する', 'internal/slack/api.go', '\t\tvar hasMore bool\n', '\t\tif len(resp.Messages) < want {\n\t\t\treturn out, nil\n\t\t}\n\t\tvar hasMore bool\n', './internal/slack/', 'TestShortPagesAreFollowed'),
    ('1 回あたりの limit を -n のまま送る（API 上限を超える）', 'internal/slack/api.go', '\t\tparams.Set("limit", strconv.Itoa(min(want, messagePageLimit)))', '\t\tparams.Set("limit", strconv.Itoa(want))', './internal/slack/', 'TestHistoryPagesUntilLimit'),
    ('1 ページの limit を 200 に戻す（-n 1000 で 5 回呼ぶ）', 'internal/slack/api.go', 'const messagePageLimit = 1000', 'const messagePageLimit = 200', './internal/slack/', 'TestSmallLimitIsSingleCall'),
    ('ts の重複除去をやめる（replies の親の再掲を二重に出す）', 'internal/slack/api.go', '\t\t\t\tif seen[msg.Ts] {\n\t\t\t\t\tcontinue\n\t\t\t\t}\n', '', './internal/slack/', 'TestRepliesDedupesRepeatedParent'),
    ('2 ページ目以降に 1 件多く頼むのをやめる（親の再掲で空回りする）', 'internal/slack/api.go', '\t\t\twant++\n', '', './internal/slack/', 'TestRepliesDedupesRepeatedParent'),
    ('has_more なのにカーソルが空を完了扱いにする', 'internal/slack/api.go', '\t\t\tif hasMore {', '\t\t\tif false && hasMore {', './internal/slack/', 'TestHasMoreWithoutCursorIsTruncation'),
    ('メッセージのページング打ち切りを無音で握り潰す', 'internal/slack/api.go', '\treturn out, &TruncatedError{Method: m.String(), Pages: maxPages, Count: len(out), Hint: hint}', '\t_ = hint\n\treturn out, nil', './internal/slack/', 'TestMessagePagingReportsTruncation'),
    ('途中失敗で取得済みページを捨てる（history / replies）', 'internal/slack/api.go', '\t\t\tif len(out) > 0 {\n\t\t\t\treturn out, &PartialError{Method: m.String(), Count: len(out), Err: err}\n\t\t\t}\n', '', './internal/slack/', 'TestMidPagingFailureReturnsPartial'),
    ('途中失敗で取得済みページを捨てる（channels）', 'internal/slack/api.go', '\t\tif len(out) > 0 {\n\t\t\treturn out, &PartialError{Method: MethodConversationsList.String(), Count: len(out), Err: err}\n\t\t}\n', '', './internal/slack/', 'TestMidPagingFailureReturnsPartial'),
    ('途中失敗で取得済みページを捨てる（users）', 'internal/slack/api.go', '\t\t\tif len(out) > 0 {\n\t\t\t\treturn out, &PartialError{Method: MethodUsersList.String(), Count: len(out), Err: err}\n\t\t\t}\n', '', './internal/slack/', 'TestMidPagingFailureReturnsPartial'),
    ('打ち切り案内から「-name では避けられない」を落とす（効かない回避策の案内へ戻す）', 'internal/slack/api.go', 'Count: len(out), Hint: truncHintChannels}', 'Count: len(out)}', './internal/slack/', 'TestTruncationHintDoesNotRecommendNameFilter'),
    ('打ち切り・途中失敗を振り分けず取得分ごと捨てる（history）', 'cmd/slack/history.go', '\tmsgs, err := sess.Client.History(ctx, channelID, count, oldest, latest)\n\tafter, err := splitListErr(err)', '\tmsgs, err := sess.Client.History(ctx, channelID, count, oldest, latest)\n\tvar after error', './cmd/slack/', 'TestListCommandsHandleTruncation'),
    ('途中失敗を完了扱い（rc=0）にする', 'cmd/slack/main.go', '\tcase slack.IsPartial(err):\n\t\treturn err, nil', '\tcase slack.IsPartial(err):\n\t\treturn nil, nil', './cmd/slack/', 'TestSplitListErr'),
    ('部分結果を出力した後に途中失敗を返さない', 'cmd/slack/main.go', '\tfmt.Print(render())\n\treturn after', '\tfmt.Print(render())\n\treturn nil', './cmd/slack/', 'TestFinishListRendersThenReturnsAfter'),
    ('ログインページをネットワーク障害と同じく即 return する', 'internal/slack/resolve.go', '\treturn errors.As(err, &apiErr) || errors.As(err, &notJSON)', '\treturn errors.As(err, &apiErr) || (false && errors.As(err, &notJSON))', './internal/slack/', 'TestResolveTriesNextProfileAfterLoginPage'),
    ('応答を上限で黙って切り詰める', 'internal/slack/client.go', '\traw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))', '\traw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))', './internal/slack/', 'TestOversizedResponseIsReported'),
    ('上限ちょうどの応答を拒否する（境界の取り違え）', 'internal/slack/client.go', '\tif int64(len(raw)) > maxResponseBytes {', '\tif int64(len(raw)) >= maxResponseBytes {', './internal/slack/', 'TestOversizedResponseIsReported'),
    ('Retry-After の HTTP-date にも「秒」を付ける', 'internal/slack/client.go', '\treturn fmt.Sprintf("しばらく（Retry-After: %q）", v)', '\treturn v + " 秒"', './internal/slack/', 'TestRetryAfterFormats'),
    ('Keychain の失敗で次のプロファイルへ進む（EnvError で止めない）', 'internal/slack/resolve.go', '\tif auth.IsEnvError(err) {\n\t\treturn err\n\t}\n\tif is, ok', '\tif is, ok', './internal/slack/', 'TestResolveStopsOnEnvironmentError'),
    ('読み取りの問題で探索全体を止める（後ろの正常なプロファイルを使わない）', 'internal/slack/resolve.go', '\tif auth.IsEnvError(err) {\n\t\treturn err\n\t}\n\tif is, ok', '\tif _, ok := auth.AsProfileIssue(profile, err); auth.IsEnvError(err) || ok {\n\t\treturn err\n\t}\n\tif is, ok', './internal/slack/', 'TestResolveContinuesPastUnreadableProfile'),
    ('読めなかったプロファイルを記録しない（全滅時の案内が消える）', 'internal/slack/resolve.go', '\t\tfi.issues = append(fi.issues, is)\n', '\t\t_ = is\n', './internal/slack/', 'TestResolveReportsReadIssuesWhenAllFail'),
    ('leveldb の個別ファイルの読み取り失敗を黙って捨てる', 'internal/auth/token.go', '\t\t\tskipped.Add(err)\n\t\t\tcontinue\n', '\t\t\tcontinue\n', './internal/auth/', 'TestUnreadableLevelDBFilesAreReported'),
    ('トークンが無いとき、読めなかったファイルを添えない', 'internal/auth/token.go', '\t\tif err := skipped.AsError("Slack のトークン（xoxc-…）"); err != nil {\n\t\t\treturn nil, err\n\t\t}\n', '', './internal/auth/', 'TestUnreadableLevelDBFilesAreReported'),
    ('トークンが取れていても読めないファイルがあれば失敗にする', 'internal/auth/token.go', '\tout := tc.result()\n\tif len(out) == 0 {', '\tout := tc.result()\n\tif true {', './internal/auth/', 'TestUnreadableLevelDBFilesAreReported'),
    ('ワークスペースの痕跡が無いとき、読めなかったファイルを添えない', 'internal/auth/discover.go', '\t\tif err := skipped.AsError("ワークスペースの痕跡"); err != nil {\n\t\t\treturn nil, err\n\t\t}\n', '', './internal/auth/', 'TestUnreadableLevelDBFilesAreReported'),
    ('ワークスペース検出で作業領域の異常を候補なしに畳む', 'cmd/slack/config_cmd.go', '\t\t\tif auth.IsEnvError(err) {\n\t\t\t\treturn nil, nil, err\n\t\t\t}\n', '', './cmd/slack/', 'TestDiscoveryStopsOnTempRootFailure'),
    ('JSON 出力のときに途中失敗を返さない', 'cmd/slack/main.go', '\t\tif err := printJSON(items); err != nil {\n\t\t\treturn err\n\t\t}\n\t\treturn after', '\t\tif err := printJSON(items); err != nil {\n\t\t\treturn err\n\t\t}\n\t\treturn nil', './cmd/slack/', 'TestFinishListRendersThenReturnsAfter'),
    ('0 件のときに途中失敗を返さない', 'cmd/slack/main.go', '\t\tfmt.Fprintln(os.Stderr, "0 件")\n\t\treturn after', '\t\tfmt.Fprintln(os.Stderr, "0 件")\n\t\treturn nil', './cmd/slack/', 'TestFinishListRendersThenReturnsAfter'),
    ('コマンドが finishList に after を渡さない（channels）', 'cmd/slack/channels.go', '\treturn finishList(cfg.JSON, channels, func() string { return channelColumns.Render(channels, cols, !noHeader) }, after)', '\t_ = after\n\treturn finishList(cfg.JSON, channels, func() string { return channelColumns.Render(channels, cols, !noHeader) }, nil)', './cmd/slack/', 'TestListCommandsHandleTruncation'),
    ('別ワークスペースが見つかった分岐で読み取りの問題の案内を落とす', 'internal/slack/resolve.go', '\t\tb.WriteString(scope)', '\t\tb.WriteString(profileScopeNote(profiles, profileFixed))', './internal/slack/', 'TestResolveReportsReadIssuesWhenAllFail'),
    ('ワークスペース検出で読めないプロファイルを記録しない', 'cmd/slack/config_cmd.go', '\t\t\t\tissues = append(issues, is)\n', '\t\t\t\t_ = is\n', './cmd/slack/', 'TestDiscoverySkipsUnreadableProfile'),
    ('ワークスペース検出で読めないプロファイルに当たったら止める', 'cmd/slack/config_cmd.go', '\t\t\tcontinue // Local Storage が無い等は「候補なし」', '\t\t\tbreak', './cmd/slack/', 'TestDiscoverySkipsUnreadableProfile'),
    ('Local Storage の Stat のアクセス拒否を「見つからない」にする', 'internal/auth/token.go', '\t\tif os.IsPermission(err) {\n\t\t\treturn "", chromecookie.ReadFailure("Local Storage ", dir, err)\n\t\t}\n', '', './internal/auth/', 'TestLocalStoragePermissionDeniedIsReadDenied'),
    ('Local Storage コピー時のアクセス拒否を素のエラーに戻す', 'internal/auth/token.go', '\t\t\treturn "", nil, nil, chromecookie.ReadFailure("Local Storage ", src, err)', '\t\t\treturn "", nil, nil, fmt.Errorf("Local Storage を読み取れませんでした（アクセス拒否）: %s", src)', './internal/auth/', 'TestLocalStoragePermissionDeniedIsReadDenied'),
    ('d cookie が無いとき、chromecookie の診断（鍵違い・読めないファイル）を捨てる', 'internal/auth/cookie.go', '\tif err := res.Diagnose(fmt.Sprintf("%s 宛ての %q cookie ", host, slackCookieName)); err != nil {\n\t\treturn err\n\t}\n', '', './internal/auth/', 'TestDCookieNotFoundKeepsDiagnosis'),
    ('Cookie DB が無いときに slack-cli のフラグ名を添えない', 'internal/auth/cookie.go', '\t\tif chromecookie.IsMissing(err) {\n\t\t\treturn "", fmt.Errorf("%w\\n%s", err, profileHint)\n\t\t}\n', '', './internal/auth/', 'TestDCookieNotFoundGuidance'),
    # scheduled-messages は drafts.list のうち、予約日時があり送信済みでも削除済みでもないものだけを出す（internal/slack/scheduled.go）。
    ('予約投稿に送信済みを含める', 'internal/slack/scheduled.go', 'return d.DateScheduled > 0 && !d.IsSent && !d.IsDeleted', 'return d.DateScheduled > 0 && !d.IsDeleted', './internal/slack/', 'TestScheduledMessagesPicksScheduledDrafts'),
    ('予約投稿に削除済みを含める', 'internal/slack/scheduled.go', 'return d.DateScheduled > 0 && !d.IsSent && !d.IsDeleted', 'return d.DateScheduled > 0 && !d.IsSent', './internal/slack/', 'TestScheduledMessagesPicksScheduledDrafts'),
    ('予約投稿にただの下書きを含める', 'internal/slack/scheduled.go', 'return d.DateScheduled > 0 && !d.IsSent && !d.IsDeleted', 'return !d.IsSent && !d.IsDeleted', './internal/slack/', 'TestScheduledMessagesPicksScheduledDrafts'),
    ('drafts.list に件数を渡さない（10 件で切れる）', 'internal/slack/scheduled.go', 'url.Values{"limit": {strconv.Itoa(draftsLimit)}}', 'url.Values{"x": {strconv.Itoa(draftsLimit)}}', './internal/slack/', 'TestScheduledMessagesPicksScheduledDrafts'),
    ('宛先の無い予約を落とす', 'internal/slack/scheduled.go', '\t\tif len(d.Destinations) == 0 {', '\t\tif false {', './internal/slack/', 'TestScheduledMessagesPicksScheduledDrafts'),
    ('2 つ目以降の宛先を落とす', 'internal/slack/scheduled.go', '\t\tfor _, dst := range d.Destinations {', '\t\tfor _, dst := range d.Destinations[:min(1, len(d.Destinations))] {', './internal/slack/', 'TestScheduledMessagesPicksScheduledDrafts'),
    ('drafts.list の続きが残っても完了に見せる', 'internal/slack/scheduled.go', '\tif resp.HasMore {', '\tif false {', './internal/slack/', 'TestScheduledMessagesReportsHasMore'),
    ('予約投稿を日時順に並べない', 'cmd/slack/scheduled_messages.go', '\t\tif out[i].Time != out[j].Time {\n\t\t\treturn out[i].Time < out[j].Time\n\t\t}\n\t\treturn out[i].ID < out[j].ID', '\t\treturn false', './cmd/slack/', 'TestSelectScheduled'),
    ('名前を取れない宛先を空にする（ID を消す）', 'cmd/slack/scheduled_messages.go', '\t\tfmt.Fprintf(w, "警告: 宛先 %s の名前を取れませんでした（ID で出します）: %v\\n", id, err)\n\t\treturn id', '\t\treturn ""', './cmd/slack/', 'TestLabelScheduled'),
    ('同じ宛先を何度も問い合わせる', 'cmd/slack/scheduled_messages.go', '\t\t\tnames[p.Channel] = name\n', '', './cmd/slack/', 'TestLabelScheduled'),
    ('自分との DM を相手の ID で出す', 'cmd/slack/scheduled_messages.go', '\tcase ch.IsIM && self != "" && ch.User == self:', '\tcase false:', './cmd/slack/', 'TestLabelScheduled'),
    ('scheduled-messages が余分な引数（以前の ls）を黙って受け付ける', 'cmd/slack/scheduled_messages.go', '\tif fs.NArg() > 0 {', '\tif false {', './cmd/slack/', 'TestScheduledMessagesRejectsArgs'),
    ('打ち切り・途中失敗を振り分けず取得分ごと捨てる（scheduled-messages）', 'cmd/slack/scheduled_messages.go', '\tafter, err := splitListErr(err)', '\tvar after error', './cmd/slack/', 'TestListCommandsHandleTruncation'),
    ('コマンドが finishList に after を渡さない（scheduled-messages）', 'cmd/slack/scheduled_messages.go', '\treturn finishList(cfg.JSON, rows, func() string { return scheduledColumns.Render(rows, cols, !noHeader) }, after)', '\t_ = after\n\treturn finishList(cfg.JSON, rows, func() string { return scheduledColumns.Render(rows, cols, !noHeader) }, nil)', './cmd/slack/', 'TestListCommandsHandleTruncation'),
    ('scheduled-messages がローカル設定を検査せずに接続する', 'cmd/slack/scheduled_messages.go', '\tif done, err := parseArgs(fs, scheduledHelp, args); err != nil || done {', '\tif err := fs.Parse(args); err != nil {', './cmd/slack/', 'TestLocalConfigGuardsAreWired'),
    # blocks を読めなかった本文と、読めて空の本文を分ける（issue 009）。
    ('blocks を読めなくても読めたことにする', 'internal/slack/blocks.go', 'if err := json.Unmarshal(raw, &blocks); err != nil {\n\t\treturn "", false', 'if err := json.Unmarshal(raw, &blocks); err != nil {\n\t\treturn "", true', './internal/slack/', 'TestBotMessageWithoutUsableBlocks'),
    ('blocks の無い本文を読めなかったことにする', 'internal/slack/blocks.go', 'if len(raw) == 0 {\n\t\treturn "", true', 'if len(raw) == 0 {\n\t\treturn "", false', './internal/slack/', 'TestScheduledMessagesSeparatesUnreadableFromEmpty'),
    ('bot の発言で読めなかった印を捨てる', 'internal/slack/types.go', 'm.BlocksText, m.BlocksUnreadable = text, !ok', 'm.BlocksText, _ = text, !ok', './internal/slack/', 'TestBotMessageWithoutUsableBlocks'),
    ('予約投稿の宛先ごとの行で読めなかった印を落とす', 'internal/slack/scheduled.go', '\t\t\tm := base\n', '\t\t\tm := ScheduledMessage{ID: d.ID, Time: d.DateScheduled, Text: text}\n', './internal/slack/', 'TestScheduledMessagesSeparatesUnreadableFromEmpty'),
    ('予約投稿の -json に読めた予約でも blocks_unreadable を出す', 'internal/slack/scheduled.go', 'json:"blocks_unreadable,omitempty"`', 'json:"blocks_unreadable"`', './internal/slack/', 'TestScheduledMessageJSONBlocksUnreadable'),
    ('人の発言の blocks も読んで印を立てる', 'internal/slack/types.go', '\tif m.BotID != "" {\n\t\ttext, ok := renderBlocks', '\tif true {\n\t\ttext, ok := renderBlocks', './internal/slack/', 'TestHumanMessageBlocksNeverUnreadable'),
    ('読めた発言の -json にも blocks_unreadable を出す', 'internal/slack/types.go', 'json:"blocks_unreadable,omitempty"`', 'json:"blocks_unreadable"`', './internal/slack/', 'TestMessageJSONBlocksUnreadable'),
    ('本文が空の予約に印を出さない', 'cmd/slack/scheduled_messages.go', '\tcase r.Text == "":\n\t\treturn textEmpty\n', '', './cmd/slack/', 'TestScheduledTextColumnSeparatesStates'),
    ('読めなかった予約に印を出さない', 'cmd/slack/scheduled_messages.go', '\tcase r.BlocksUnreadable:\n\t\treturn textUnreadable\n', '', './cmd/slack/', 'TestScheduledTextColumnSeparatesStates'),
    ('読めなかった件数が 0 でも警告する', 'cmd/slack/unreadable.go', '\tif n > 0 {\n', '\tif n >= 0 {\n', './cmd/slack/', 'TestWarnUnreadableBlocks'),
    ('search で読めなかった blocks を警告しない', 'cmd/slack/search.go', '\twarnUnreadableMessages(os.Stderr, res.Matches)\n', '', './cmd/slack/', 'TestBlocksFetchersWarnUnreadable'),
    ('thread で読めなかった blocks を警告しない', 'cmd/slack/history.go', 'fs.Arg(1), count)\n\tafter, err := splitListErr(err)\n\tif err != nil {\n\t\treturn err\n\t}\n\twarnUnreadableMessages(os.Stderr, msgs)\n', 'fs.Arg(1), count)\n\tafter, err := splitListErr(err)\n\tif err != nil {\n\t\treturn err\n\t}\n', './cmd/slack/', 'TestBlocksFetchersWarnUnreadable'),
    ('search の警告を -json のときだけ出す', 'cmd/slack/search.go', '\twarnUnreadableMessages(os.Stderr, res.Matches)\n', '\tif cfg.JSON {\n\t\twarnUnreadableMessages(os.Stderr, res.Matches)\n\t}\n', './cmd/slack/', 'TestBlocksFetchersWarnUnreadable'),
    ('search で読めなかった blocks の警告を stdout に出す', 'cmd/slack/search.go', 'warnUnreadableMessages(os.Stderr, res.Matches)', 'warnUnreadableMessages(os.Stdout, res.Matches)', './cmd/slack/', 'TestBlocksFetchersWarnUnreadable'),
    ('search で取った一覧と別のものを警告に通す', 'cmd/slack/search.go', 'warnUnreadableMessages(os.Stderr, res.Matches)', 'warnUnreadableMessages(os.Stderr, nil)', './cmd/slack/', 'TestBlocksFetchersWarnUnreadable'),
    ('発言の警告で読めなかった印を見ない', 'cmd/slack/unreadable.go', 'func(m slack.Message) bool { return m.BlocksUnreadable }', 'func(m slack.Message) bool { return m.BotID != "" }', './cmd/slack/', 'TestWarnUnreadableMessages'),
    ('-match で読めなかった予約を落とす', 'cmd/slack/scheduled_messages.go', 'if p.BlocksUnreadable || containsFold(p.Text, match) {', 'if containsFold(p.Text, match) {', './cmd/slack/', 'TestSelectScheduledKeepsUnreadable'),
    ('予約投稿の一覧を警告に通さない', 'cmd/slack/scheduled_messages.go', '\twarnScheduled(os.Stderr, posts, time.Now())\n', '', './cmd/slack/', 'TestBlocksFetchersWarnUnreadable'),
    ('予約投稿の警告に今の時刻を渡さない', 'cmd/slack/scheduled_messages.go', 'warnScheduled(os.Stderr, posts, time.Now())', 'warnScheduled(os.Stderr, posts, time.Time{})', './cmd/slack/', 'TestBlocksFetchersWarnUnreadable'),
    ('予約投稿の警告で読めなかった件数を出さない', 'cmd/slack/scheduled_messages.go', '\twarnUnreadableBlocks(w, posts, func(p slack.ScheduledMessage) bool { return p.BlocksUnreadable },\n\t\t"表では"+textUnreadable+"と出します。-json では blocks_unreadable: true が付きます")\n', '', './cmd/slack/', 'TestWarnScheduled'),
    ('ちょうど今の予約を過ぎたものとして数える', 'cmd/slack/scheduled_messages.go', 'if p.Time < now.Unix() {', 'if p.Time <= now.Unix() {', './cmd/slack/', 'TestWarnScheduled'),
    ('時刻を過ぎた予約を宛先ごとの行で数える', 'cmd/slack/scheduled_messages.go', 'overdue[p.ID] = true', 'overdue[p.ID+p.Channel] = true', './cmd/slack/', 'TestWarnScheduled'),
    ('時刻を過ぎた予約を警告しない', 'cmd/slack/scheduled_messages.go', 'if n := len(overdue); n > 0 {', 'if n := len(overdue); n < 0 {', './cmd/slack/', 'TestWarnScheduled'),
    # 全コマンドに掛けている検査の一覧は、main の振り分けと openSession の呼び出しから数えた対象と突き合わせる（cmd/slack/command_coverage_test.go）。
    ('root の help の検査の一覧からコマンドを外す', 'cmd/slack/help_layout_test.go', '"users", "scheduled-messages", "whoami"', '"users", "whoami"', './cmd/slack/', 'TestCommandListsCoverDispatch'),
    ('打ち切りの検査の一覧からコマンドを外す', 'cmd/slack/truncation_test.go', '\t"cmdScheduledMessages": "scheduled_messages.go",\n', '', './cmd/slack/', 'TestCommandListsCoverDispatch'),
    ('打ち切りの検査の対象外の一覧からコマンドを外す', 'cmd/slack/command_coverage_test.go', '\t"cmdFile":   "ファイルを 1 つ落とす（一覧ではない）",\n', '', './cmd/slack/', 'TestCommandListsCoverDispatch'),
    ('接続の前の検査の一覧から openSession を呼ぶ関数を外す', 'cmd/slack/config_write_test.go', ', "file.go": {"cmdFile"},', ',', './cmd/slack/', 'TestCommandListsCoverDispatch'),
    ('どの一覧にも入れずにサブコマンドを足す', 'cmd/slack/main.go', '\tcase "setup":\n', '\tcase "setup2":\n\t\terr = cmdSetup(args)\n\tcase "setup":\n', './cmd/slack/', 'TestCommandListsCoverDispatch'),
    ('予約投稿の日時を端末の時間帯で出す', 'cmd/slack/jst.go', '\tt = t.In(jst)\n', '\tt = t.In(time.Local)\n', './cmd/slack/', 'TestScheduledDatetimeIsJST'),
    ('root の help に説明の行を書き足す', 'cmd/slack/main.go', 'はじめて使うとき:  slack setup\n', 'はじめて使うとき:  slack setup\n補足の 1 行\n', './cmd/slack/', 'TestTopUsageIsSummaryOnly'),
]


# COMPILE_GUARDED は「型で閉じている」ことを確かめる変異。
#
# 🚨 こちらは red ではなく **build-error が期待値**。テストで守るのではなく
# コンパイラで守っている性質なので、判定の向きが逆になる。
# （名前: ファイル, 置換前, 置換後）
COMPILE_GUARDED = [
    # シグナルハンドラの引数の型で閉じている性質は chromecookie へ移した。
]


def run(cmd, cwd):
    p = subprocess.run(cmd, cwd=cwd, shell=True, capture_output=True, text=True)
    return p.returncode, p.stdout, p.stderr


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--list", action="store_true", help="変異の一覧だけ表示する")
    ap.add_argument("--json", action="store_true", help="結果を JSON で出す")
    args = ap.parse_args()

    if args.list:
        for i, m in enumerate(MUTATIONS, 1):
            print(f"{i:2d}. {m[0]}  ({m[1]} -> {m[5]})")
        return 0

    # 🚨 作業ツリーには当てない。コピーへ当てる（変異が残ったまま commit される事故を防ぐ）。
    work = tempfile.mkdtemp(prefix="slack-cli-mutation-")
    root = os.path.join(work, "repo")
    try:
        # 🚨 ignore_patterns("slack") は internal/slack と cmd/slack まで巻き込む
        # （パターンは階層を問わずディレクトリ名に一致する）。除外はリポジトリ直下だけに限る。
        def ignore(dirpath, names):
            if os.path.abspath(dirpath) != REPO:
                return set()
            return {n for n in names if n in {".git", "tmp", "dist", "slack"}}

        shutil.copytree(REPO, root, ignore=ignore)

        rc, out, err = run("go test -count=1 ./...", root)
        if rc != 0:
            print("baseline が緑ではない。先にテストを通すこと:\n" + (out or err), file=sys.stderr)
            return 2

        results = []
        for name, path, old, new, pkg, testname in MUTATIONS:
            full = os.path.join(root, path)
            src = open(full, encoding="utf-8").read()
            if src.count(old) != 1:
                results.append((name, "not-applied", f"置換対象が {src.count(old)} 箇所（1 箇所であるべき）"))
                continue
            open(full, "w", encoding="utf-8").write(src.replace(old, new, 1))
            try:
                if open(full, encoding="utf-8").read() == src:
                    results.append((name, "not-applied", "ファイルが変わっていない"))
                    continue
                rc, out, err = run("go build ./...", root)
                if rc != 0:
                    results.append((name, "build-error", (err or out).strip().splitlines()[0][:160]))
                    continue
                rc, out, err = run(f"go test -count=1 -run '^{testname}$' {pkg}", root)
                combined = out + err
                if f"--- FAIL: {testname}" in combined:
                    verdict, detail = "red", ""
                elif "no tests to run" in combined:
                    verdict, detail = "not-run", f"{testname} が実行されていない"
                elif rc == 0:
                    verdict, detail = "GREEN", "変異したのにテストが緑（テストが守っていない）"
                else:
                    verdict, detail = "red(別要因の可能性)", combined.strip().splitlines()[-1][:160]
                results.append((name, verdict, detail))
            finally:
                open(full, "w", encoding="utf-8").write(src)
        # 型で閉じている性質: 変異がコンパイルエラーになることを確かめる
        for name, path, old, new in COMPILE_GUARDED:
            full = os.path.join(root, path)
            src = open(full, encoding="utf-8").read()
            if src.count(old) != 1:
                results.append((name, "not-applied", f"置換対象が {src.count(old)} 箇所（1 箇所であるべき）"))
                continue
            open(full, "w", encoding="utf-8").write(src.replace(old, new, 1))
            try:
                rc, out, err = run("go build ./...", root)
                if rc != 0:
                    results.append((name, "red", "コンパイルエラー（型で閉じている）"))
                else:
                    results.append((name, "GREEN", "コンパイルが通ってしまう（型で閉じていない）"))
            finally:
                open(full, "w", encoding="utf-8").write(src)
    finally:
        shutil.rmtree(work, ignore_errors=True)

    bad = [r for r in results if r[1] != "red"]
    if args.json:
        print(json.dumps([{"変異": n, "判定": v, "備考": d} for n, v, d in results], ensure_ascii=False, indent=1))
    else:
        for n, v, d in results:
            mark = "OK  " if v == "red" else "NG  "
            print(f"{mark}{v:<24} {n}" + (f"  -- {d}" if d else ""))
    print(f"\n変異 {len(results)} 件 / red {len(results) - len(bad)} 件 / 要確認 {len(bad)} 件")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
