package slack

import (
	"encoding/json"
	"strconv"
	"strings"
)

// block は Block Kit の 1 ブロック（とその入れ子の要素）。本文を組み立てるのに使う欄だけを持つ。
//
// text は header / section では {"type":"plain_text"|"mrkdwn","text":...} のオブジェクト、
// rich_text の要素では文字列で来る。どちらも受けるため json.RawMessage で持ち、textOf で読む。
type block struct {
	Type     string          `json:"type"`
	Text     json.RawMessage `json:"text"`
	Elements []block         `json:"elements"`
	Fields   []block         `json:"fields"`
	URL      string          `json:"url"`
	UserID   string          `json:"user_id"`
	GroupID  string          `json:"usergroup_id"`
	Channel  string          `json:"channel_id"`
	Name     string          `json:"name"`  // emoji の名前
	Range    string          `json:"range"` // broadcast（here / channel / everyone）
	Style    json.RawMessage `json:"style"` // rich_text_list では "bullet" / "ordered"、text では装飾のオブジェクト
	Indent   int             `json:"indent"`
	AltText  string          `json:"alt_text"`
	Fallback string          `json:"fallback"` // date
}

// textOf は text 欄を文字列で返す（文字列でもオブジェクトでもよい）。
func (b block) textOf() string {
	if len(b.Text) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(b.Text, &s); err == nil {
		return s
	}
	var obj struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(b.Text, &obj); err == nil {
		return obj.Text
	}
	return ""
}

func (b block) listStyle() string {
	var s string
	if err := json.Unmarshal(b.Style, &s); err == nil {
		return s
	}
	return ""
}

// renderBlocks は blocks を、画面で読める平文に組み立てる。ブロックの間は改行でつなぐ。
//
// ok は blocks を []block として読めたか。読めない（配列でない・欄の型が違う）ときは ("", false) を返す。
// 読めて本文が空のとき（("", true)。要素の無い rich_text だけの予約など。2026-12-15 実測）と区別するため、
// 空文字だけで返さない（Slack の応答の形が変わったことが、空の本文に隠れる）。
// 知らない種類のブロックは「[種類]」の印を残す（黙って落とすと、本文が欠けたことに気づけない）。
func renderBlocks(raw json.RawMessage) (text string, ok bool) {
	if len(raw) == 0 {
		return "", true
	}
	var blocks []block
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return "", false
	}
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if s := renderBlock(b); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n"), true
}

func renderBlock(b block) string {
	switch b.Type {
	case "header":
		return "## " + b.textOf()
	case "divider":
		return "---"
	case "section":
		lines := []string{}
		if s := b.textOf(); s != "" {
			lines = append(lines, s)
		}
		for _, f := range b.Fields {
			if s := f.textOf(); s != "" {
				lines = append(lines, s)
			}
		}
		return strings.Join(lines, "\n")
	case "markdown":
		return b.textOf()
	case "context":
		words := []string{}
		for _, e := range b.Elements {
			if s := e.textOf(); s != "" {
				words = append(words, s)
			} else if e.AltText != "" {
				words = append(words, "["+e.AltText+"]")
			}
		}
		return strings.Join(words, " ")
	case "rich_text":
		// 段落 (rich_text_section) は自分の末尾に改行を持つことがある（"\n\n" で段落を区切る）。
		// 改行で終わっていないときだけ改行を足して、次の要素を次の行から始める。
		var sb strings.Builder
		for _, e := range b.Elements {
			s := renderRichElement(e)
			if s == "" {
				continue
			}
			if sb.Len() > 0 && !strings.HasSuffix(sb.String(), "\n") {
				sb.WriteString("\n")
			}
			sb.WriteString(s)
		}
		return strings.TrimRight(sb.String(), "\n")
	case "image":
		if b.AltText != "" {
			return "[image: " + b.AltText + "]"
		}
		return "[image]"
	default:
		return "[" + b.Type + "]"
	}
}

// renderRichElement は rich_text の直下の要素（section / list / preformatted / quote）を組み立てる。
func renderRichElement(e block) string {
	switch e.Type {
	case "rich_text_section":
		return renderInline(e.Elements)
	case "rich_text_list":
		prefix := strings.Repeat("  ", e.Indent)
		lines := make([]string, 0, len(e.Elements))
		for i, item := range e.Elements {
			mark := "- "
			if e.listStyle() == "ordered" {
				mark = strconv.Itoa(i+1) + ". "
			}
			lines = append(lines, prefix+mark+strings.TrimRight(renderInline(item.Elements), "\n"))
		}
		return strings.Join(lines, "\n")
	case "rich_text_preformatted":
		return "```\n" + strings.TrimRight(renderInline(e.Elements), "\n") + "\n```"
	case "rich_text_quote":
		body := strings.TrimRight(renderInline(e.Elements), "\n")
		return "> " + strings.ReplaceAll(body, "\n", "\n> ")
	default:
		return "[" + e.Type + "]"
	}
}

// renderInline は rich_text の行内の要素（text / link / user など）をつなぐ。
func renderInline(elems []block) string {
	var sb strings.Builder
	for _, e := range elems {
		switch e.Type {
		case "text":
			sb.WriteString(e.textOf())
		case "link":
			label := e.textOf()
			if label == "" || label == e.URL {
				sb.WriteString(e.URL)
			} else {
				sb.WriteString(label + " (" + e.URL + ")")
			}
		case "user":
			sb.WriteString("<@" + e.UserID + ">")
		case "usergroup":
			sb.WriteString("<!subteam^" + e.GroupID + ">")
		case "channel":
			sb.WriteString("<#" + e.Channel + ">")
		case "broadcast":
			sb.WriteString("@" + e.Range)
		case "emoji":
			sb.WriteString(":" + e.Name + ":")
		case "date":
			sb.WriteString(e.Fallback)
		default:
			sb.WriteString("[" + e.Type + "]")
		}
	}
	return sb.String()
}
