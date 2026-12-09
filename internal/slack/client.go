// Package slack は Slack の Web API を **読み取り専用** かつ **単一ワークスペース限定** で叩く。
//
// 安全装置は 2 つあり、どちらも「うっかり」では外れないようにしてある:
//   - メソッドの allowlist（method.go）: 型で閉じ、送信直前にも突き合わせる
//   - ワークスペース限定（本ファイル）: 接続先ホストは New で固定し、
//     リクエスト組み立ては do の 1 箇所だけに集約する
package slack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jiikko/slack-cli/internal/config"
)

const userAgent = "slack-cli (Chrome cookie session; read-only)"

// maxResponseBytes はレスポンスの読み取り上限（暴走した応答でメモリを食い潰さない）。
const maxResponseBytes = 32 * 1024 * 1024

// Client は https://<workspace>.slack.com/api/ だけを叩くクライアント。
type Client struct {
	http *http.Client
	// fileHTTP は files.slack.com からファイルを落とす用（fetchFile だけが使う）。作り方とリダイレクトの拒否は http と同じ
	// newHTTPClient で、違うのは時間の上限だけ（大きなファイルは 30 秒で落としきれない）。
	fileHTTP  *http.Client
	workspace string       // acme
	host      string       // acme.slack.com
	token     string       // xoxc-…
	cookie    string       // d cookie の値（xoxd-…）
	retry     *RetryBudget // nil なら 429 で待たない（retry.go の WithRetry）
	// channelCache はチャンネル一覧のキャッシュ（channelcache.go）。nil なら使わない
	channelCache *ChannelCache
}

// Option は Client の組み立てオプション（テストでの差し替え用）。
type Option func(*Client)

// WithHTTPClient は HTTP クライアントを差し替える（API 用とファイル用の両方）。
func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) { c.http, c.fileHTTP = h, h }
}

// apiTimeout は API の 1 回の呼び出しの上限。fileTimeout はファイル 1 つを落とす上限（本文の読み取りを含む）。
const (
	apiTimeout  = 30 * time.Second
	fileTimeout = 30 * time.Minute
)

// newHTTPClient は資格情報を持ち越さないクライアントを作る。
//
// 🚨 Slack の API はリダイレクトを返さない。Go の既定は 3xx を追い、Cookie /
// Authorization は**別ドメインへは剥がれる**が **https→http のダウングレードでは
// 剥がれない**（stdlib はホスト名しか比較せず scheme を見ない）。
// ここでは追う理由が無いので、リダイレクトは一切追わずにエラーにする
// （= ワークスペース限定を 3xx で迂回されない）。
func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return fmt.Errorf("API がリダイレクト（%s）を返しました。資格情報を送らずに中止します", req.URL.Redacted())
		},
	}
}

// New は対象ワークスペース専用のクライアントを作る。
//
// workspace はここで検証し、以後 host は固定される。呼び出し側が URL を組み立てる
// 経路は無い（do 以外にリクエストを作る場所を作らないこと）。
func New(workspace, token, cookie string, opts ...Option) (*Client, error) {
	ws := config.NormalizeWorkspace(workspace)
	if err := config.ValidateWorkspace(ws); err != nil {
		return nil, err
	}
	if strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("API トークン（xoxc-…）が空です")
	}
	if err := validateCookieValue(cookie); err != nil {
		return nil, err
	}
	c := &Client{
		http:      newHTTPClient(apiTimeout),
		fileHTTP:  newHTTPClient(fileTimeout),
		workspace: ws,
		host:      ws + ".slack.com",
		token:     token,
		cookie:    cookie,
	}
	for _, o := range opts {
		o(c)
	}
	return c, nil
}

// Workspace は接続先ワークスペース（サブドメイン）を返す。
func (c *Client) Workspace() string { return c.workspace }

// Host は接続先ホストを返す。
func (c *Client) Host() string { return c.host }

// validateCookieValue は cookie 値がヘッダに載せて安全な文字だけかを確かめる。
//
// 🚨 値は Chrome の DB を復号して得たもの。制御文字（CR/LF）が混ざると
// ヘッダインジェクションの経路になるため、送信前に弾く。
func validateCookieValue(v string) error {
	if strings.TrimSpace(v) == "" {
		return fmt.Errorf("セッション cookie（d）が空です")
	}
	for i := 0; i < len(v); i++ {
		b := v[i]
		if b < 0x21 || b > 0x7e || b == '"' || b == ';' || b == ',' || b == '\\' {
			return fmt.Errorf("セッション cookie に使えない文字が含まれています（%d バイト目）", i+1)
		}
	}
	return nil
}

// APIError は ok:false のレスポンス。
type APIError struct {
	Method string
	Code   string
}

// 再ログインの案内を出すべきエラーコード（仕様 §8）。
var authErrorCodes = map[string]bool{
	"not_authed":       true,
	"invalid_auth":     true,
	"token_revoked":    true,
	"token_expired":    true,
	"account_inactive": true,
	"no_permission":    false, // 権限不足は再ログインでは直らない
}

// IsAuth は「Chrome で再ログインすれば直る」種類のエラーかを返す。
func (e *APIError) IsAuth() bool { return authErrorCodes[e.Code] }

func (e *APIError) Error() string {
	if e.IsAuth() {
		return fmt.Sprintf(
			"Slack の認証に失敗しました（%s: %s）。\n"+
				"  Chrome で対象ワークスペースに再ログインしてから、もう一度実行してください。\n"+
				"  ログイン後もこのエラーが続く場合は Chrome を完全に終了（cmd+Q）してから再実行してください。",
			e.Method, e.Code)
	}
	return fmt.Sprintf("Slack API エラー（%s: %s）", e.Method, e.Code)
}

// NotJSONError は HTTP 200 なのに本文が JSON ではなかった応答（ログインページ等）。
//
// 🚨 型で区別すること。素の fmt.Errorf にすると、Resolve が「ネットワーク障害」と同じ扱いで
// 即座に返し、後ろの候補（別プロファイルの有効なセッション）が試されない。
// ログインページが返る = その cookie のセッションが切れている、なので「未認証」に近い。
type NotJSONError struct {
	Method string
}

func (e *NotJSONError) Error() string {
	return fmt.Sprintf("JSON ではない応答を受け取りました（%s）。Chrome で再ログインしてから試してください", e.Method)
}

// ResponseTooLargeError は応答が maxResponseBytes を超えたことを表す。
//
// 🚨 黙って切り詰めないこと。切り詰めた本文は JSON として壊れているので、
// 「JSON ではない応答 = 再ログインして」という**誤った案内**に化ける。
type ResponseTooLargeError struct {
	Method string
	Limit  int64
}

func (e *ResponseTooLargeError) Error() string {
	return fmt.Sprintf("応答が大きすぎます（%s: %d バイトを超えました）。-n などで取得件数を減らしてください", e.Method, e.Limit)
}

// retryAfterText は Retry-After ヘッダを案内文の「待つ時間」の部分にする。
//
// Retry-After は秒数（整数）か HTTP-date のどちらか（RFC 9110 §10.2.3）。
// 整数として解釈できたときだけ「秒」を付ける。それ以外は値をそのまま（%q で）示す
// （"Wed, 21 Oct … GMT 秒" のような文にしない）。
func retryAfterText(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "しばらく"
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return strconv.Itoa(n) + " 秒"
	}
	return fmt.Sprintf("しばらく（Retry-After: %q）", v)
}

// do は Slack API を 1 回呼ぶ。**HTTP リクエストを発行する唯一の場所**。
//
// 🚨 ここを増やさないこと。ホスト固定・allowlist・資格情報の載せ方は、この 1 箇所に
// 集約されていることで初めて「テストで担保できる」形になる。
// wiring_test.go が「http クライアントの Do 呼び出しはこの関数の中だけ」を AST で固定している。
func (c *Client) do(ctx context.Context, m Method, params url.Values) (json.RawMessage, error) {
	// ②: allowlist の実行時ガード（型で閉じていても package 内の新しいコードは通りうる）。
	if !isAllowed(m.name) {
		return nil, fmt.Errorf(
			"読み取り専用 allowlist に無いメソッドは呼べません: %q。\n"+
				"  このツールは読み取り専用です（internal/slack/method.go の allowlist を参照）", m.name)
	}

	endpoint := &url.URL{Scheme: "https", Host: c.host, Path: "/api/" + m.name}

	// 🚨 token は**必ずボディへ**。クエリ文字列に入れると、url.Error や
	// リダイレクト・プロキシのログなど「URL を含む文字列」すべてに載って漏れる。
	body := url.Values{}
	for k, vs := range params {
		body[k] = vs
	}
	body.Set("token", c.token)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), strings.NewReader(body.Encode()))
	if err != nil {
		return nil, err
	}

	// 最後の砦: 送信直前に接続先を確認する（組み立てを間違えても他ワークスペースへは出さない）。
	if req.URL.Scheme != "https" || req.URL.Host != c.host {
		return nil, fmt.Errorf("接続先が対象ワークスペース（%s）と異なります: %s", c.host, req.URL.Redacted())
	}

	req.Header.Set("Cookie", "d="+c.cookie)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("リクエスト失敗（%s）: %w", endpoint.Redacted(), err)
	}
	defer resp.Body.Close()

	// 上限 +1 まで読み、超えたかどうかを判定できるようにする（上限ちょうどで切ると区別できない）。
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, &APIError{Method: m.name, Code: "invalid_auth"}
	case http.StatusTooManyRequests:
		return nil, newRateLimitError(m.name, resp.Header.Get("Retry-After"))
	default:
		return nil, fmt.Errorf("予期しないステータス %d（%s）", resp.StatusCode, m.name)
	}
	if int64(len(raw)) > maxResponseBytes {
		return nil, &ResponseTooLargeError{Method: m.name, Limit: maxResponseBytes}
	}

	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		// HTML が返る = ログインページ等（セッション切れ）の可能性が高い。
		return nil, &NotJSONError{Method: m.name}
	}
	if !env.OK {
		code := env.Error
		if code == "" {
			code = "unknown_error"
		}
		return nil, &APIError{Method: m.name, Code: code}
	}
	return json.RawMessage(raw), nil
}

// call は do を呼び、結果を v へデコードする。
func (c *Client) call(ctx context.Context, m Method, params url.Values, v any) (json.RawMessage, error) {
	raw, err := c.callRetrying(ctx, m, params)
	if err != nil {
		return nil, err
	}
	if v != nil {
		if err := json.Unmarshal(raw, v); err != nil {
			return nil, fmt.Errorf("%s のレスポンス解析に失敗: %w", m.name, err)
		}
	}
	return raw, nil
}

// nextCursor は cursor ページングの次カーソルを取り出す。
func nextCursor(raw json.RawMessage) string {
	cursor, _ := pageState(raw)
	return cursor
}

// pageState は次カーソルと has_more を取り出す。
func pageState(raw json.RawMessage) (cursor string, hasMore bool) {
	var env envelope
	if json.Unmarshal(raw, &env) != nil {
		return "", false
	}
	return strings.TrimSpace(env.ResponseMetadata.NextCursor), env.HasMore
}

// filesHost はファイルを落とす接続先。ワークスペースのホストで頼むとここへリダイレクトされる（2026-12-09 実測）ので、
// ファイルに限ってこのホストへ d cookie を送る（README「安全のための制約」1.）。
const filesHost = "files.slack.com"

// FileLoginPageError は、ファイルを頼んだのに HTML（ログインページなど）が返ったことを表す。
type FileLoginPageError struct{}

func (e *FileLoginPageError) Error() string {
	return "ファイルの代わりに HTML の応答を受け取りました。Chrome で再ログインしてから試してください"
}

// fetchFile は files.slack.com から 1 つのファイルを落として w に書く。**do の次の、HTTP リクエストを発行する 2 つ目の場所**。
//
// 🚨 ここを増やさないこと（wiring_test.go が do とこの関数の 2 か所に固定している）。URL は fileDownloadURL で照合したものだけを受ける。
// 書き始めるのは、ステータス・Content-Type・Content-Length を確かめた後（w が stdout のとき、誤った応答を 1 バイトも流さない）。
// 書いたバイト数が want と違えば失敗にする（途中で切れた・余分に来た応答を成功にしない）。
func (c *Client) fetchFile(ctx context.Context, u *url.URL, cookie string, want int64, wantHTML bool, w io.Writer) error {
	if err := validateCookieValue(cookie); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	// 最後の砦: 送信直前に接続先を確認する。
	if req.URL.Scheme != "https" || req.URL.Host != filesHost {
		return fmt.Errorf("接続先が %s と異なります: %s", filesHost, req.URL.Redacted())
	}
	// トークンは送らない（d cookie だけで取れる。2026-12-09 実測）。
	req.Header.Set("Cookie", "d="+cookie)
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.fileHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("ファイルの取得に失敗（%s）: %w", req.URL.Redacted(), err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return &APIError{Method: "files.slack.com", Code: "invalid_auth"}
	case http.StatusNotFound:
		return fmt.Errorf("ファイルが見つかりません（%s）", req.URL.Redacted())
	case http.StatusTooManyRequests:
		return newRateLimitError("files.slack.com", resp.Header.Get("Retry-After"))
	default:
		return fmt.Errorf("予期しないステータス %d（ファイルの取得）", resp.StatusCode)
	}
	if !wantHTML && strings.HasPrefix(strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type"))), "text/html") {
		return &FileLoginPageError{}
	}
	// 圧縮されていない応答は、書く前に大きさで食い違いを見つけられる（圧縮されていれば Go が展開し、ContentLength は -1）。
	if resp.ContentLength >= 0 && resp.ContentLength != want {
		return fmt.Errorf("ファイルの大きさが files.info と食い違います（応答 %d バイト・files.info %d バイト）", resp.ContentLength, want)
	}

	n, err := io.Copy(w, io.LimitReader(resp.Body, want+1))
	if err != nil {
		return fmt.Errorf("ファイルの書き出しに失敗（%d バイト書いた後）: %w", n, err)
	}
	if n > want {
		return fmt.Errorf("ファイルが files.info の大きさ（%d バイト）より大きい応答を受け取りました", want)
	}
	if n < want {
		return fmt.Errorf("ファイルが途中で切れました（%d バイト中 %d バイト）", want, n)
	}
	return nil
}
