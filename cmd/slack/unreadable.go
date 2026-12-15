package main

import (
	"fmt"
	"io"

	"github.com/jiikko/slack-cli/internal/slack"
)

// warnUnreadableMessages は発言（history・thread・search）の blocks を読めなかった件数を知らせる。
// 読めなかった bot の発言は Message.FullText が text（通知用の要約のことがある）に戻る。
func warnUnreadableMessages(w io.Writer, msgs []slack.Message) {
	warnUnreadableBlocks(w, msgs, func(m slack.Message) bool { return m.BlocksUnreadable },
		"本文は text で出します。-json では blocks_unreadable: true が付きます")
}

// warnUnreadableBlocks は本文の blocks を読めなかった件数を 1 行で知らせる（1 件ごとに出すと、全件が読めないときに溢れる）。
// fallback は読めなかった本文をどう出したか。
func warnUnreadableBlocks[T any](w io.Writer, items []T, unreadable func(T) bool, fallback string) {
	n := 0
	for _, it := range items {
		if unreadable(it) {
			n++
		}
	}
	if n > 0 {
		fmt.Fprintf(w, "警告: 一覧のうち %d 件の本文（blocks）を読めませんでした。Slack の応答の形が変わった可能性があります（%s）\n", n, fallback)
	}
}
