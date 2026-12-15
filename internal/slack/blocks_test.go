package slack

import (
	"encoding/json"
	"strings"
	"testing"
)

// botReply は bot の返信の 1 件。形は 2026-11-24 に conversations.replies で取った bot の返信
// （header・divider・rich_text の section / list / link）に合わせて作った値で、本文は作ったもの。
// text は通知用の要約だけで、本文は blocks にある。
const botReply = `{
  "type": "message", "user": "U0BOT", "bot_id": "B0BOT", "ts": "1795499029.639799",
  "text": "要約だけの 1 段落。",
  "blocks": [
    {"type": "rich_text", "elements": [
      {"type": "rich_text_section", "elements": [
        {"type": "text", "text": "要約だけの 1 段落。", "style": {"bold": true}}
      ]}
    ]},
    {"type": "divider"},
    {"type": "header", "text": {"type": "plain_text", "text": "案 1：タスクロールを使う", "emoji": true}, "level": 2},
    {"type": "rich_text", "elements": [
      {"type": "rich_text_section", "elements": [
        {"type": "text", "text": "運用ルール（"},
        {"type": "link", "url": "https://example.com/rule", "text": "S3 の運用ルール"},
        {"type": "text", "text": "）を確認した。\n\n"}
      ]},
      {"type": "rich_text_list", "style": "bullet", "indent": 0, "elements": [
        {"type": "rich_text_section", "elements": [{"type": "text", "text": "メリット : 手間がゼロ"}]},
        {"type": "rich_text_section", "elements": [{"type": "text", "text": "デメリット : prefix のガードレールが無い"}]}
      ]},
      {"type": "rich_text_list", "style": "ordered", "indent": 1, "elements": [
        {"type": "rich_text_section", "elements": [{"type": "text", "text": "入れ子の 1 つ目"}]}
      ]},
      {"type": "rich_text_preformatted", "elements": [{"type": "text", "text": "aws sts assume-role"}]},
      {"type": "rich_text_quote", "elements": [{"type": "text", "text": "引用 1 行目\n引用 2 行目"}]}
    ]},
    {"type": "section", "text": {"type": "mrkdwn", "text": "*section の本文*"}, "fields": [{"type": "mrkdwn", "text": "欄 A"}]},
    {"type": "context", "elements": [{"type": "mrkdwn", "text": "ワークスペース: 例"}, {"type": "image", "image_url": "https://example.com/i.png", "alt_text": "icon"}]},
    {"type": "video"}
  ]
}`

// humanMessage は人の発言。blocks は text と同じ中身の rich_text。
const humanMessage = `{
  "type": "message", "user": "U1", "ts": "1795501588.501639",
  "text": "&gt; *引用*\n<@U2> 了解です",
  "blocks": [{"type": "rich_text", "elements": [{"type": "rich_text_section", "elements": [
    {"type": "text", "text": "了解です"}
  ]}]}]
}`

func decodeMessage(t *testing.T, s string) Message {
	t.Helper()
	var m Message
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	return m
}

// bot の発言は blocks の本文を組み立て、text は API の値のまま残す。
func TestBotMessageBlocksText(t *testing.T) {
	m := decodeMessage(t, botReply)
	if m.Text != "要約だけの 1 段落。" {
		t.Errorf("text を書き換えている: %q", m.Text)
	}
	want := strings.Join([]string{
		"要約だけの 1 段落。",
		"---",
		"## 案 1：タスクロールを使う",
		"運用ルール（S3 の運用ルール (https://example.com/rule)）を確認した。",
		"",
		"- メリット : 手間がゼロ",
		"- デメリット : prefix のガードレールが無い",
		"  1. 入れ子の 1 つ目",
		"```",
		"aws sts assume-role",
		"```",
		"> 引用 1 行目",
		"> 引用 2 行目",
		"*section の本文*",
		"欄 A",
		"ワークスペース: 例 [icon]",
		"[video]",
	}, "\n")
	if m.BlocksText != want {
		t.Errorf("BlocksText が違う\n got: %q\nwant: %q", m.BlocksText, want)
	}
	if m.FullText() != want {
		t.Errorf("FullText が blocks の本文を返していない: %q", m.FullText())
	}
}

// 人の発言は blocks を組み立てず、FullText は text を返す。
func TestHumanMessageKeepsText(t *testing.T) {
	m := decodeMessage(t, humanMessage)
	if m.BlocksText != "" {
		t.Errorf("人の発言の blocks を組み立てている: %q", m.BlocksText)
	}
	if m.FullText() != m.Text {
		t.Errorf("FullText が text と違う: %q", m.FullText())
	}
}

// -json の出力には blocks を載せず、blocks_text は bot の発言にだけ出す。
func TestMessageJSONShape(t *testing.T) {
	for _, tc := range []struct {
		name           string
		in             string
		wantBlocksText bool
	}{
		{"bot", botReply, true},
		{"human", humanMessage, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := json.Marshal(decodeMessage(t, tc.in))
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatal(err)
			}
			if _, ok := got["blocks"]; ok {
				t.Errorf("blocks を出力している: %s", out)
			}
			if _, ok := got["blocks_text"]; ok != tc.wantBlocksText {
				t.Errorf("blocks_text の有無が違う (want %v): %s", tc.wantBlocksText, out)
			}
			if _, ok := got["text"]; !ok {
				t.Errorf("text が無い: %s", out)
			}
		})
	}
}

// blocks が配列でない・無い bot の発言でも、ページ全体の解析を落とさず text を使う。
// blocks を読めなかったときだけ BlocksUnreadable を立てる（無い・null は読めたものとして扱う。issue 009）。
func TestBotMessageWithoutUsableBlocks(t *testing.T) {
	for _, tc := range []struct {
		in         string
		unreadable bool
	}{
		{`{"bot_id":"B1","text":"本文"}`, false},
		{`{"bot_id":"B1","text":"本文","blocks":null}`, false},
		{`{"bot_id":"B1","text":"本文","blocks":"壊れた値"}`, true},
		{`{"bot_id":"B1","text":"本文","blocks":{"type":"rich_text"}}`, true},
		{`{"bot_id":"B1","text":"本文","blocks":[{"type":1}]}`, true},
	} {
		m := decodeMessage(t, tc.in)
		if m.FullText() != "本文" {
			t.Errorf("%s: FullText = %q", tc.in, m.FullText())
		}
		if m.BlocksUnreadable != tc.unreadable {
			t.Errorf("%s: BlocksUnreadable = %v, want %v", tc.in, m.BlocksUnreadable, tc.unreadable)
		}
	}
}

// 人の発言の blocks は組み立てないので、形が違っても読めなかったことにしない。
func TestHumanMessageBlocksNeverUnreadable(t *testing.T) {
	if m := decodeMessage(t, `{"user":"U1","text":"本文","blocks":"壊れた値"}`); m.BlocksUnreadable {
		t.Errorf("人の発言で BlocksUnreadable が立った: %+v", m)
	}
}

// -json の blocks_unreadable は読めなかったときだけ出す（読めた発言の -json の形を変えない）。
func TestMessageJSONBlocksUnreadable(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{botReply, false},
		{`{"bot_id":"B1","text":"本文","blocks":"壊れた値"}`, true},
	} {
		out, err := json.Marshal(decodeMessage(t, tc.in))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(out), `"blocks_unreadable":true`); got != tc.want {
			t.Errorf("blocks_unreadable の有無が違う (want %v): %s", tc.want, out)
		}
		if !tc.want && strings.Contains(string(out), "blocks_unreadable") {
			t.Errorf("読めた発言に blocks_unreadable を出している: %s", out)
		}
	}
}

// 応答の 1 ページ（messages の配列）を読むとき、Message の他の欄が今までどおり埋まる。
func TestMessageUnmarshalKeepsOtherFields(t *testing.T) {
	var page struct {
		Messages []Message `json:"messages"`
	}
	in := `{"messages":[{"user":"U1","ts":"1.0","thread_ts":"1.0","reply_count":2,"latest_reply":"2.0","text":"t","permalink":"p","channel":"C1"}]}`
	if err := json.Unmarshal([]byte(in), &page); err != nil {
		t.Fatal(err)
	}
	m := page.Messages[0]
	if m.User != "U1" || m.Ts != "1.0" || m.ThreadTs != "1.0" || m.ReplyCount != 2 || m.LatestReply != "2.0" || m.Text != "t" || m.Perma != "p" || m.Channel.ID != "C1" {
		t.Errorf("欄が落ちている: %+v", m)
	}
}
