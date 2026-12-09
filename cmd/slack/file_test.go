package main

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiikko/slack-cli/internal/config"
	"github.com/jiikko/slack-cli/internal/slack"
)

// -o を付けないときの名前は「ファイルID.拡張子」。Slack で付いた名前は使わず、拡張子も英数字だけを残す。
func TestDefaultFileName(t *testing.T) {
	cases := map[string]string{
		"資料.pptx":         "F0AAA.pptx",
		"CLAUDE.md":       "F0AAA.md",
		"Makefile":        "F0AAA",
		"../../etc/x.sh":  "F0AAA.sh",
		"a.tar.gz":        "F0AAA.gz",
		"x.p/ng":          "F0AAA",
		"x.\u202egnp.exe": "F0AAA.exe",
		"x.":              "F0AAA",
		"x.abcdefghijk":   "F0AAA",
		"":                "F0AAA",
	}
	for name, want := range cases {
		if got := defaultFileName(&slack.File{ID: "F0AAA", Name: name}); got != want {
			t.Errorf("defaultFileName(%q) = %q, want %q", name, got, want)
		}
	}
}

// stderr に出す名前は、制御文字と書式の文字（RTL の上書きなど）を落とす。
func TestDisplayName(t *testing.T) {
	if got := displayName(&slack.File{Name: "a\u202egnp.exe\x1b[31m\n"}); got != "agnp.exe[31m" {
		t.Errorf("displayName = %q", got)
	}
	if got := displayName(&slack.File{Title: "題"}); got != "題" {
		t.Errorf("名前が無いときに title を使っていない: %q", got)
	}
}

// 書き出す先が既にあれば、Slack に問い合わせる前に使い方の誤りで止める（symlink も「ある」に数える）。
func TestFileRefusesExistingTargetBeforeConnecting(t *testing.T) {
	dir := t.TempDir()
	isolateConfig(t)
	exist := filepath.Join(dir, "x.pptx")
	if err := os.WriteFile(exist, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "nowhere"), link); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{exist, link} {
		err := cmdFile([]string{"-o", p, "F0AAA"})
		var ue *config.UsageError
		if !errors.As(err, &ue) || !strings.Contains(err.Error(), "既にあります") {
			t.Errorf("%s: 「既にあります」で止まらなかった: %v", p, err)
		}
	}
	if b, _ := os.ReadFile(exist); string(b) != "keep" {
		t.Errorf("既にあるファイルが変わった: %q", b)
	}
}

// ファイル ID の形でないものは、使い方の誤りにする。
func TestFileRejectsBadID(t *testing.T) {
	isolateConfig(t)
	for _, id := range []string{"", "f0aaa", "F0", "../F0AAA", "F0AAA/x", "C0123456789"} {
		err := cmdFile([]string{id})
		var ue *config.UsageError
		if !errors.As(err, &ue) || !strings.Contains(err.Error(), "ファイル ID") {
			t.Errorf("%q: ファイル ID の誤りで止まらなかった: %v", id, err)
		}
	}
}

// 落としている間に書き出す先が作られたら、上書きせずに使い方の誤りで止め、作られた中身を残す。一時ファイルも残さない。
func TestDownloadToPathDoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "F0AAA.png")
	err := downloadToPath(target, "F0AAA", func(w io.Writer) error {
		if err := os.WriteFile(target, []byte("other"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := io.WriteString(w, "downloaded")
		return err
	})
	var ue *config.UsageError
	if !errors.As(err, &ue) {
		t.Fatalf("使い方の誤りにならなかった: %v", err)
	}
	if b, _ := os.ReadFile(target); string(b) != "other" {
		t.Errorf("作られた中身を上書きした: %q", b)
	}
	assertNoPart(t, dir)
}

// 落とせたら名前を付け、失敗したら書き出す先も一時ファイルも残さない。
func TestDownloadToPath(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "F0AAA.png")
	if err := downloadToPath(target, "F0AAA", func(w io.Writer) error { _, err := io.WriteString(w, "ok"); return err }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "ok" {
		t.Errorf("中身 = %q", b)
	}
	assertNoPart(t, dir)

	failed := filepath.Join(dir, "F0BBB.png")
	err := downloadToPath(failed, "F0BBB", func(w io.Writer) error {
		_, _ = io.WriteString(w, "half")
		return errors.New("切れた")
	})
	if err == nil {
		t.Fatal("失敗が返らなかった")
	}
	if _, err := os.Lstat(failed); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("失敗したのに書き出す先がある: %v", err)
	}
	assertNoPart(t, dir)
}

func assertNoPart(t *testing.T, dir string) {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, ".slack-file-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 0 {
		t.Errorf("一時ファイルが残った: %v", m)
	}
}

// /dev/null は端末に数えない（-o - の出力を捨てるときに止めない）。
func TestIsTerminalExcludesDevNull(t *testing.T) {
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if isTerminal(f) {
		t.Error("/dev/null を端末と判定した")
	}
}

// キャラクタデバイス（端末）なら止め、/dev/null と普通のファイルは止めない。
func TestIsTerminalInfo(t *testing.T) {
	null, err := os.Stat(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	zero, err := os.Stat("/dev/zero") // /dev/null 以外のキャラクタデバイスの代わり
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Stat("file_test.go")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		st, null os.FileInfo
		want     bool
	}{
		{"キャラクタデバイス", zero, null, true},
		{"/dev/null", null, null, false},
		{"普通のファイル", file, null, false},
		{"/dev/null を読めない", null, nil, true},
	}
	for _, c := range cases {
		if got := isTerminalInfo(c.st, c.null); got != c.want {
			t.Errorf("%s: %v（期待 %v）", c.name, got, c.want)
		}
	}
}
