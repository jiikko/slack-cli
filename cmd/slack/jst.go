package main

import (
	"fmt"
	"time"
)

// jst は日時を読み書きする時間帯。端末の TZ に依らず日本時間で出す。
var jst = time.FixedZone("JST", 9*60*60)

var jaWeekdays = [...]string{"日", "月", "火", "水", "木", "金", "土"}

// formatJST は 2026-12-21 (月) 09:00 の形にする。
func formatJST(t time.Time) string {
	t = t.In(jst)
	return fmt.Sprintf("%s (%s) %s", t.Format("2006-01-02"), jaWeekdays[t.Weekday()], t.Format("15:04"))
}
