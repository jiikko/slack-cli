package slack

import (
	"encoding/json"
	"fmt"
	"strings"
)

// envelope は Slack API の共通レスポンス枠。
type envelope struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
	Warning string `json:"warning"`
	// HasMore は history / replies が返す「続きがある」。next_cursor と食い違うことがあるので両方見る。
	HasMore          bool `json:"has_more"`
	ResponseMetadata struct {
		NextCursor string   `json:"next_cursor"`
		Messages   []string `json:"messages"`
	} `json:"response_metadata"`
}

// AuthTest は auth.test のレスポンス。
type AuthTest struct {
	URL    string `json:"url"`     // https://<workspace>.slack.com/
	Team   string `json:"team"`    // 表示名
	TeamID string `json:"team_id"` // T...
	User   string `json:"user"`
	UserID string `json:"user_id"`
	BotID  string `json:"bot_id"`
}

// Message は search.messages / conversations.history / conversations.replies の 1 件。
//
// channel は search.messages にはオブジェクトであり、history/replies には基本的に無い（呼び出し側で補う）。
// history でも一部のメッセージは文字列で持つ（MessageChannel を参照）。
type Message struct {
	Type     string `json:"type"`
	User     string `json:"user"`
	Username string `json:"username"`
	BotID    string `json:"bot_id"`
	Ts       string `json:"ts"`
	ThreadTs string `json:"thread_ts"`
	// ReplyCount / LatestReply は conversations.history がスレッドの親にだけ付ける。親が期間より古くても
	// 返信が新しいスレッドを、replies を親ごとに呼ばずに見つけるのに使う。search と replies の応答には無いので
	// omitempty にして、それらの -json の形を変えない。
	ReplyCount  int    `json:"reply_count,omitempty"`
	LatestReply string `json:"latest_reply,omitempty"`
	Text        string `json:"text"`
	// BlocksText は bot の発言の blocks を平文に組み立てたもの（UnmarshalJSON が埋める）。
	// bot は本文を blocks に入れ、text には通知用の要約しか入れないことがある（2026-11-24 実測:
	// text は冒頭の 1 段落 161 字で、本文は header と rich_text の 20 ブロックにあった）。
	// 人の発言の blocks は text と同じ中身なので組み立てない。text は API の値のまま残す
	// （slack-bbs などが mrkdwn の text を読んでいる）。
	BlocksText string `json:"blocks_text,omitempty"`
	// BlocksUnreadable は bot の発言の blocks を読めなかったこと（BlocksText は空で、FullText は text に戻る）。
	// 読めたときは omitempty で欄を出さず、-json の形を変えない。
	BlocksUnreadable bool `json:"blocks_unreadable,omitempty"`
	// Reactions は history と replies の応答にあり、search.messages の応答には無い（2026-12-04 実測: リアクションの
	// 付いた発言が検索結果に出ても reactions は無かった）。omitempty にして、リアクションの無い発言と search の -json の形を変えない。
	Reactions []Reaction `json:"reactions,omitempty"`
	// Files は添付ファイル。history・replies・search.messages のどの応答にもある（2026-12-09 実測）。
	// omitempty にして、添付の無い発言の -json の形を変えない。
	Files   []File         `json:"files,omitempty"`
	Perma   string         `json:"permalink"`
	Channel MessageChannel `json:"channel"`
	// ChannelID は history/replies のように channel が無いレスポンスで、
	// 呼び出し側が引数のチャンネルを埋めるための欄。
	//
	// 🚨 json:"-" にしないこと。TSV の channel 列はここへフォールバックするのに、
	// -json 出力だけチャンネルが落ちる（jq に流す用途で効く）。
	ChannelID string `json:"channel_id,omitempty"`
}

// Reaction はメッセージに付いたリアクションの 1 種類。Users は押した人のユーザー ID で、人数は Count を読む
// （Users の長さが Count と一致するとは限らない）。
type Reaction struct {
	Name  string   `json:"name"`
	Count int      `json:"count"`
	Users []string `json:"users,omitempty"`
}

// UnmarshalJSON は API の 1 件を読み、bot の発言なら blocks から BlocksText を組み立てる。
// blocks そのものは持たない（-json の出力に載せると、全件の大きさが倍になる）。
func (m *Message) UnmarshalJSON(b []byte) error {
	type plain Message // UnmarshalJSON を持たない型にして、自分を再帰で呼ばないようにする
	var v struct {
		plain
		Blocks json.RawMessage `json:"blocks"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*m = Message(v.plain)
	if m.BotID != "" {
		text, ok := renderBlocks(v.Blocks)
		m.BlocksText, m.BlocksUnreadable = text, !ok
	}
	return nil
}

// FullText は画面に出る本文を返す。bot の blocks があればそちら、無ければ text。
func (m Message) FullText() string {
	if m.BlocksText != "" {
		return m.BlocksText
	}
	return m.Text
}

// File は発言に付いた添付ファイル、または files.info の file。
//
// URL を持たないもの（mode が external・tombstone・hidden_by_limit）があるので、URL の欄は omitempty にする。
// 落とせるのは mode が hosted のものだけ（file.go）。
type File struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	Title      string `json:"title,omitempty"`
	Mimetype   string `json:"mimetype,omitempty"`
	Filetype   string `json:"filetype,omitempty"`
	PrettyType string `json:"pretty_type,omitempty"`
	// Size は欄が無いときに nil（0 バイトのファイルと分ける。大きさの照合で、欄の無い応答を 0 バイトとして成功にしない）
	Size               *int64 `json:"size,omitempty"`
	Mode               string `json:"mode,omitempty"`
	URLPrivate         string `json:"url_private,omitempty"`
	URLPrivateDownload string `json:"url_private_download,omitempty"`
	Permalink          string `json:"permalink,omitempty"`
}

// FilesText は TSV の files 列に出す形（"名前 (ID)" を ", " でつなぐ）。ID は slack file に渡す値。
func (m Message) FilesText() string {
	parts := make([]string, 0, len(m.Files))
	for _, f := range m.Files {
		name := f.Name
		if name == "" {
			name = f.Title
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", name, f.ID))
	}
	return strings.Join(parts, ", ")
}

// ReactionsText は TSV の reactions 列に出す形（":name:x数" を空白でつなぐ）。
// 区切りに × を使わない: 端末によって 1 桁にも 2 桁にもなる字で、幅で揃える道具とずれる。
func (m Message) ReactionsText() string {
	parts := make([]string, 0, len(m.Reactions))
	for _, r := range m.Reactions {
		parts = append(parts, fmt.Sprintf(":%s:x%d", r.Name, r.Count))
	}
	return strings.Join(parts, " ")
}

// MessageChannel は Message の channel 欄。
//
// search.messages は {"id": ..., "name": ...} のオブジェクトで返すが、conversations.history の一部の
// メッセージは "C..." の文字列 (チャンネル ID) で返す (2026-10-06 実測。オブジェクト前提で受けると、
// その 1 件のせいでページ全体の解析が失敗して history が rc=1 で終わる)。どちらの形も受ける。
// 出力 (-json) は常にオブジェクトの形にする。
type MessageChannel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// UnmarshalJSON は、オブジェクト・文字列・null のどれでも受ける。それ以外の形は誤りとして返す。
func (c *MessageChannel) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	var id string
	if err := json.Unmarshal(b, &id); err == nil {
		*c = MessageChannel{ID: id}
		return nil
	}
	type plain MessageChannel // UnmarshalJSON を持たない型にして、自分を再帰で呼ばないようにする
	var v plain
	if err := json.Unmarshal(b, &v); err != nil {
		return fmt.Errorf("channel がオブジェクト・文字列・null のどれでもない (%s): %w", b, err)
	}
	*c = MessageChannel(v)
	return nil
}

// SearchResult は search.messages の結果。
type SearchResult struct {
	Total    int
	Page     int
	Pages    int
	Matches  []Message
	RawPaged json.RawMessage `json:"-"`
}

// Channel は conversations.list / conversations.info の 1 件。
type Channel struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	IsPrivate  bool   `json:"is_private"`
	IsArchived bool   `json:"is_archived"`
	IsMember   bool   `json:"is_member"`
	// IsIM と User は DM（conversations.info の D…）のときだけ入る（相手のユーザー ID）
	IsIM       bool   `json:"is_im,omitempty"`
	User       string `json:"user,omitempty"`
	NumMembers int    `json:"num_members"`
	Topic      struct {
		Value string `json:"value"`
	} `json:"topic"`
	Purpose struct {
		Value string `json:"value"`
	} `json:"purpose"`
}

// User は users.list / users.info の 1 件。
type User struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	RealName string `json:"real_name"`
	Deleted  bool   `json:"deleted"`
	IsBot    bool   `json:"is_bot"`
	Profile  struct {
		Email       string `json:"email"`
		RealName    string `json:"real_name"`
		DisplayName string `json:"display_name"`
	} `json:"profile"`
}

// Email は取得できたメールアドレスを返す（権限が無ければ空）。
func (u User) Email() string { return u.Profile.Email }

// DisplayName は表示に使う名前を返す。
func (u User) DisplayName() string {
	if u.RealName != "" {
		return u.RealName
	}
	if u.Profile.RealName != "" {
		return u.Profile.RealName
	}
	return u.Profile.DisplayName
}
