package slack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jiikko/slack-cli/internal/auth"
)

const (
	apiCookie   = "xoxd-SENTINEL-API-COOKIE"
	filesCookie = "xoxd-SENTINEL-FILES-COOKIE"
	fileToken   = "xoxc-SENTINEL-FILE-TOKEN-DO-NOT-LEAK"
	goodFileURL = "https://files.slack.com/files-pri/T1-F0AAA/download/%E8%B3%87%E6%96%99.pptx"
)

// hostCreds は宛先のホストごとに別の cookie を返す（ファイルの取得で files.slack.com 宛ての cookie を選び直したかを見る）。
type hostCreds struct{ fakeCreds }

func (hostCreds) Cookie(profile, host string) (string, error) {
	if host == filesHost {
		return filesCookie, nil
	}
	return apiCookie, nil
}

var _ Credentials = hostCreds{}

// fileTransport は files.info（ワークスペースのホスト）と files.slack.com の両方を模す。送ったものを記録する。
type fileTransport struct {
	mu   sync.Mutex
	reqs []*http.Request

	info string // files.info の file の JSON
	// files.slack.com の応答
	status      int
	contentType string
	body        string
	// contentLength が -1 なら長さを付けない（圧縮された応答と同じ）。nil なら body の長さ
	contentLength *int64
}

func (ft *fileTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ft.mu.Lock()
	ft.reqs = append(ft.reqs, req)
	ft.mu.Unlock()
	if req.URL.Host == filesHost {
		n := int64(len(ft.body))
		if ft.contentLength != nil {
			n = *ft.contentLength
		}
		h := http.Header{"Content-Type": []string{ft.contentType}}
		if n >= 0 {
			h.Set("Content-Length", strconv.FormatInt(n, 10))
		}
		return &http.Response{StatusCode: ft.status, Header: h, ContentLength: n, Body: io.NopCloser(strings.NewReader(ft.body)), Request: req}, nil
	}
	body := `{"ok":true,"file":` + ft.info + `}`
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func (ft *fileTransport) hosts() []string {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	out := make([]string, 0, len(ft.reqs))
	for _, r := range ft.reqs {
		out = append(out, r.URL.Host)
	}
	return out
}

func newFileSession(t *testing.T, ft *fileTransport) *Session {
	t.Helper()
	c, err := New("acme", fileToken, apiCookie, WithHTTPClient(&http.Client{Transport: ft}))
	if err != nil {
		t.Fatal(err)
	}
	return &Session{Client: c, Profile: "Profile 1", Auth: &AuthTest{TeamID: "T1"}, creds: hostCreds{fakeCreds{profiles: []auth.Profile{{Dir: "Profile 1"}}}}}
}

func infoJSON(url string, size int64, mode, mimetype string) string {
	return fmt.Sprintf(`{"id":"F0AAA","name":"資料.pptx","mimetype":%q,"size":%d,"mode":%q,"url_private_download":%q}`, mimetype, size, mode, url)
}

// files.info で取った URL から落とし、files.slack.com には files.slack.com 宛ての d cookie だけを送る（トークンは送らない）。
func TestDownloadFile(t *testing.T) {
	const content = "pptx-bytes"
	ft := &fileTransport{info: infoJSON(goodFileURL, int64(len(content)), "hosted", "application/vnd.ms-powerpoint"), status: 200, contentType: "application/vnd.ms-powerpoint", body: content}
	s := newFileSession(t, ft)
	f, err := s.Client.FileInfo(context.Background(), "F0AAA")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := s.DownloadFile(context.Background(), f, &buf); err != nil {
		t.Fatal(err)
	}
	if buf.String() != content {
		t.Errorf("中身 = %q", buf.String())
	}
	if h := ft.hosts(); len(h) != 2 || h[0] != "acme.slack.com" || h[1] != filesHost {
		t.Fatalf("送った先 = %v", h)
	}
	fr := ft.reqs[1]
	if got := fr.Header.Get("Cookie"); got != "d="+filesCookie {
		t.Errorf("files.slack.com に送った cookie = %q（files.slack.com 宛てで選び直したものであるべき）", got)
	}
	if fr.Header.Get("Authorization") != "" || strings.Contains(fr.URL.String(), fileToken) {
		t.Errorf("files.slack.com にトークンを送った: %v %s", fr.Header, fr.URL)
	}
	if fr.URL.EscapedPath() != "/files-pri/T1-F0AAA/download/%E8%B3%87%E6%96%99.pptx" {
		t.Errorf("送ったパス = %s", fr.URL.EscapedPath())
	}
}

// 照合を通らない URL・落とせないファイルには、files.slack.com へ何も送らない。
func TestDownloadFileRejectsBeforeSending(t *testing.T) {
	cases := []struct{ name, info string }{
		{"別のホスト", infoJSON("https://evil.example/files-pri/T1-F0AAA/x", 3, "hosted", "text/plain")},
		{"別のチーム", infoJSON("https://files.slack.com/files-pri/T2-F0AAA/x", 3, "hosted", "text/plain")},
		{"別のファイル", infoJSON("https://files.slack.com/files-pri/T1-F0BBB/x", 3, "hosted", "text/plain")},
		{"外部のファイル", infoJSON(goodFileURL, 3, "external", "text/plain")},
		{"削除されたファイル", infoJSON(goodFileURL, 3, "tombstone", "text/plain")},
		{"大きさが無い", `{"id":"F0AAA","mode":"hosted","url_private_download":"` + goodFileURL + `"}`},
		{"大きさが上限の外", infoJSON(goodFileURL, maxFileBytes+1, "hosted", "text/plain")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ft := &fileTransport{info: c.info, status: 200, contentType: "text/plain", body: "abc"}
			s := newFileSession(t, ft)
			f, err := s.Client.FileInfo(context.Background(), "F0AAA")
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			if err := s.DownloadFile(context.Background(), f, &buf); err == nil {
				t.Fatal("エラーにならなかった")
			}
			for _, h := range ft.hosts() {
				if h != "acme.slack.com" {
					t.Errorf("照合の前に %s へ送った", h)
				}
			}
			if buf.Len() != 0 {
				t.Errorf("何か書いた: %q", buf.String())
			}
		})
	}
}

// 応答が食い違うときは失敗にする。書く前に分かるもの（HTML・ステータス・Content-Length）は 1 バイトも書かない。
func TestDownloadFileRejectsBadResponses(t *testing.T) {
	minus1 := int64(-1)
	cases := []struct {
		name         string
		ft           *fileTransport
		size         int64
		wantNoWrites bool
		wantAuth     bool
	}{
		{"ログインページ", &fileTransport{status: 200, contentType: "text/html; charset=utf-8", body: "<html>"}, 6, true, false},
		{"認証切れ", &fileTransport{status: 403, contentType: "text/plain", body: "no"}, 2, true, true},
		{"Content-Length が違う", &fileTransport{status: 200, contentType: "text/plain", body: "abcd"}, 3, true, false},
		{"長さが分からず短い", &fileTransport{status: 200, contentType: "text/plain", body: "ab", contentLength: &minus1}, 3, false, false},
		{"長さが分からず長い", &fileTransport{status: 200, contentType: "text/plain", body: "abcdefgh", contentLength: &minus1}, 3, false, false},
		{"大文字の HTML", &fileTransport{status: 200, contentType: "Text/HTML", body: "<html>"}, 6, true, false},
		{"見つからない", &fileTransport{status: 404, contentType: "text/plain", body: "no"}, 2, true, false},
		{"レート制限", &fileTransport{status: 429, contentType: "text/plain", body: "no"}, 2, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ft := c.ft
			ft.info = infoJSON(goodFileURL, c.size, "hosted", "text/plain")
			s := newFileSession(t, ft)
			f, err := s.Client.FileInfo(context.Background(), "F0AAA")
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			err = s.DownloadFile(context.Background(), f, &buf)
			if err == nil {
				t.Fatal("エラーにならなかった")
			}
			var ae *APIError
			if c.wantAuth != (errors.As(err, &ae) && ae.IsAuth()) {
				t.Errorf("認証切れの扱い: %v", err)
			}
			if c.wantNoWrites && buf.Len() != 0 {
				t.Errorf("確かめる前に書いた: %q", buf.String())
			}
			// 長さの分からない応答でも、files.info の大きさ + 1 バイトより多くは書かない（上限なしに書き続けない）
			if int64(buf.Len()) > c.size+1 {
				t.Errorf("%d バイト書いた（上限 %d）", buf.Len(), c.size+1)
			}
		})
	}
}

// 中身が HTML のファイル（mimetype が text/html）は、HTML の応答でも落とせる。
func TestDownloadFileAllowsHTMLFile(t *testing.T) {
	ft := &fileTransport{info: infoJSON(goodFileURL, 6, "hosted", "text/html"), status: 200, contentType: "text/html", body: "<html>"}
	s := newFileSession(t, ft)
	f, err := s.Client.FileInfo(context.Background(), "F0AAA")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := s.DownloadFile(context.Background(), f, &buf); err != nil || buf.String() != "<html>" {
		t.Fatalf("err=%v 中身=%q", err, buf.String())
	}
}

func TestFileDownloadURL(t *testing.T) {
	ok := []string{
		goodFileURL,
		"https://files.slack.com/files-pri/T1-F0AAA/a.png",
	}
	for _, u := range ok {
		if _, err := fileDownloadURL(u, "T1", "F0AAA"); err != nil {
			t.Errorf("%s を拒否した: %v", u, err)
		}
	}
	ng := []string{
		"http://files.slack.com/files-pri/T1-F0AAA/a.png",
		"https://files.slack.com:443/files-pri/T1-F0AAA/a.png",
		"https://FILES.slack.com/files-pri/T1-F0AAA/a.png",
		"https://files.slack.com./files-pri/T1-F0AAA/a.png",
		"https://u@files.slack.com/files-pri/T1-F0AAA/a.png",
		"https://files.slack.com.evil.example/files-pri/T1-F0AAA/a.png",
		"https://files.slack.com/files-pri/T1-F0AAA/a.png?x=1",
		"https://files.slack.com/files-pri/T1-F0AAA/a.png?",
		"https://files.slack.com/files-pri/T1-F0AAA/a.png#x",
		"https://files.slack.com/files-pri/T1-F0AAA/",
		"https://files.slack.com/files-pri/T1-F0AAA",
		"https://files.slack.com/files-pri/T1-F0AAA//a.png",
		"https://files.slack.com/files-pri/T1-F0AAA/./a.png",
		"https://files.slack.com/files-pri/T1-F0AAA/../T2-F0AAA/a.png",
		"https://files.slack.com/files-pri/T1-F0AAA/%2e%2e/T2-F0AAA/a.png",
		"https://files.slack.com/files-pri/T1-F0AAA%2F..%2FT2-F0AAA/a.png",
		"https://files.slack.com/files-pri/T1-F0AAA/a%2Fb.png",
		"https://files.slack.com/files-pri/T1-F0AAA/a%5Cb.png",
		"https://files.slack.com/files-pri/T2-F0AAA/a.png",
		"https://files.slack.com/files-pri/T1-F0BBB/a.png",
		"https://files.slack.com/files-pri/T1-F0AAAX/a.png",
		"https://files.slack.com/files-tmb/T1-F0AAA/a.png",
		"https://files.slack.com/x/files-pri/T1-F0AAA/a.png",
		"",
	}
	for _, u := range ng {
		if _, err := fileDownloadURL(u, "T1", "F0AAA"); err == nil {
			t.Errorf("%q を通した", u)
		}
	}
	if _, err := fileDownloadURL(goodFileURL, "", "F0AAA"); err == nil {
		t.Error("チーム ID が空なのに通した")
	}
}

// ファイル用の HTTP クライアントも、API 用と同じくリダイレクトを追わない。
func TestFileHTTPClientRefusesRedirects(t *testing.T) {
	c, err := New("acme", fileToken, apiCookie)
	if err != nil {
		t.Fatal(err)
	}
	if c.http == nil || c.http.Timeout != apiTimeout {
		t.Fatalf("API 用のクライアントの上限が %v ではない: %+v", apiTimeout, c.http)
	}
	if c.fileHTTP == nil || c.fileHTTP.CheckRedirect == nil || c.fileHTTP.Timeout != fileTimeout {
		t.Fatalf("ファイル用のクライアントが newHTTPClient で作られていない: %+v", c.fileHTTP)
	}
	if err := c.fileHTTP.CheckRedirect(&http.Request{URL: mustParseURL(t, "https://files.slack.com/x")}, nil); err == nil {
		t.Error("リダイレクトを許した")
	}
}

func mustParseURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// fetchFile の最後の照合: files.slack.com 以外の URL と、ヘッダに載せられない cookie では何も送らない。
func TestFetchFileLastGuard(t *testing.T) {
	ft := &fileTransport{status: 200, contentType: "text/plain", body: "abc"}
	s := newFileSession(t, ft)
	cases := []struct{ url, cookie string }{
		{"https://acme.slack.com/files-pri/T1-F0AAA/a", filesCookie},
		{"http://files.slack.com/files-pri/T1-F0AAA/a", filesCookie},
		{goodFileURL, "xoxd-bad\r\nX: y"},
		{goodFileURL, ""},
	}
	for _, c := range cases {
		var buf bytes.Buffer
		if err := s.Client.fetchFile(context.Background(), mustParseURL(t, c.url), c.cookie, 3, false, &buf); err == nil {
			t.Errorf("%s / %q を通した", c.url, c.cookie)
		}
	}
	if len(ft.hosts()) != 0 {
		t.Errorf("送った: %v", ft.hosts())
	}
}

// files.info が頼んだのと別のファイルを返したら使わない（URL の照合は返ったファイルの ID で行うので、頼んだ ID との結び付きはここだけ）。
func TestFileInfoRejectsOtherFile(t *testing.T) {
	ft := &fileTransport{info: `{"id":"F0BBB","mode":"hosted","size":3,"url_private_download":"https://files.slack.com/files-pri/T1-F0BBB/a"}`}
	s := newFileSession(t, ft)
	if _, err := s.Client.FileInfo(context.Background(), "F0AAA"); err == nil {
		t.Fatal("別のファイルを受け入れた")
	}
}
