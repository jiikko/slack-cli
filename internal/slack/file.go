package slack

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
)

// fileIDPattern は Slack のファイル ID（F で始まる英大文字と数字）。URL の照合とファイル名に使うので、ここで形を固定する。
var fileIDPattern = regexp.MustCompile(`^F[A-Z0-9]{2,30}$`)

// ValidFileID は id がファイル ID の形かを返す。
func ValidFileID(id string) bool { return fileIDPattern.MatchString(id) }

// maxFileBytes は落とすファイルの大きさの上限（Slack に上げられるのは 1GB まで。それを超える size は信用しない）。
const maxFileBytes int64 = 2 << 30

// FileInfo は files.info でファイルの情報を取る。
func (c *Client) FileInfo(ctx context.Context, id string) (*File, error) {
	if !ValidFileID(id) {
		return nil, fmt.Errorf("ファイル ID の形ではありません: %q", id)
	}
	var resp struct {
		File File `json:"file"`
	}
	if _, err := c.call(ctx, MethodFilesInfo, url.Values{"file": {id}}, &resp); err != nil {
		return nil, err
	}
	if resp.File.ID != id {
		return nil, fmt.Errorf("files.info が別のファイル（%q）を返しました", resp.File.ID)
	}
	return &resp.File, nil
}

// fileDownloadURL は files.info が返した url_private_download を照合し、資格情報を送ってよい URL だけを返す。
//
// 🚨 d cookie はブラウザでサインインしている全ワークスペースで共有されるので、ワークスペースの限定はここのチーム ID の照合だけに懸かる。
// teamID は auth.test の team_id（設定したワークスペースと照合済みの接続のもの）を渡すこと。
//
// 通すのは https://files.slack.com/files-pri/<teamID>-<fileID>/… の形だけ。ホストは文字列の完全一致（ポート・大文字・末尾のドットを通さない）。
// パスはエスケープされた形の段ごとに見る（%2F や %2e%2e を、デコードした後の文字列で見落とさない）。
func fileDownloadURL(raw, teamID, fileID string) (*url.URL, error) {
	reject := func(why string) (*url.URL, error) {
		return nil, fmt.Errorf("ファイルの URL が想定の形ではないため、資格情報を送らずに中止しました（%s）", why)
	}
	if teamID == "" || !ValidFileID(fileID) {
		return reject("チーム ID かファイル ID が無い")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return reject("URL として読めない")
	}
	if u.Scheme != "https" || u.Host != filesHost || u.User != nil || u.Opaque != "" {
		return reject("ホストが " + filesHost + " ではない")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return reject("クエリかフラグメントが付いている")
	}
	segs := strings.Split(u.EscapedPath(), "/")
	// 先頭の空の段・files-pri・<teamID>-<fileID>・1 段以上のファイル名
	if len(segs) < 4 || segs[0] != "" || segs[1] != "files-pri" || segs[2] != teamID+"-"+fileID {
		return reject("パスが /files-pri/<チームID>-<ファイルID>/ で始まらない")
	}
	for _, seg := range segs[1:] {
		dec, err := url.PathUnescape(seg)
		if err != nil || dec == "" || dec == "." || dec == ".." || strings.ContainsAny(dec, "/\\") {
			return reject("パスに空の段・. ・.. ・区切りの文字がある")
		}
	}
	return u, nil
}

// DownloadFile は files.info で取った f を files.slack.com から落として w に書く。
//
// 落とせるのは mode が hosted で、大きさ（size）が分かるものだけ。cookie は files.slack.com 宛てで選び直す
// （ワークスペースのホスト宛ての host-only の cookie を、ブラウザが送らない相手に送らない）。
func (s *Session) DownloadFile(ctx context.Context, f *File, w io.Writer) error {
	if f.Mode != "hosted" {
		return fmt.Errorf("このファイルは落とせません（mode=%q。Slack に置かれたファイル（hosted）だけを落とせる）", f.Mode)
	}
	if f.Size == nil || *f.Size < 0 || *f.Size > maxFileBytes {
		return fmt.Errorf("files.info の大きさ（size）が無いか範囲の外のため、落とせません")
	}
	u, err := fileDownloadURL(f.URLPrivateDownload, s.Auth.TeamID, f.ID)
	if err != nil {
		return err
	}
	if s.creds == nil {
		return fmt.Errorf("資格情報の供給元がありません")
	}
	cookie, err := s.creds.Cookie(s.Profile, filesHost)
	if err != nil {
		return err
	}
	wantHTML := strings.HasPrefix(strings.ToLower(f.Mimetype), "text/html")
	return s.Client.fetchFile(ctx, u, cookie, *f.Size, wantHTML, w)
}
