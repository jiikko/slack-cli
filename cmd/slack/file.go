package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/jiikko/slack-cli/internal/config"
	"github.com/jiikko/slack-cli/internal/slack"
)

const fileHelp = `slack file - 添付ファイルを落とす（files.info で情報を取り、files.slack.com から落とす）

使い方:
  slack file [オプション] <ファイルID>

  ファイル ID は history / thread / search の -c に files を足すと出る（名前 (ファイルID)）。
  -json なら .files[].id。

オプション:
  -o <パス>   書き出す先。- なら stdout に書く。既にあるディレクトリなら、その中に下の名前で書く。
              指定しないときは、カレントディレクトリに「ファイルID.拡張子」の名前で書く
              （Slack で付いた名前は他の人が付けたもので、そのままは使わない。元の名前は stderr に出す）

  - 既にあるファイルは上書きしない（使い方の誤りとして止める）
  - 一時ファイルに書き、大きさが files.info と一致したときだけ名前を付ける。失敗したら一時ファイルを消す。Ctrl-C で止めたときは、
    書き出す先と同じディレクトリに .slack-file-<ID>-*.part が残る（手で消す。git の作業ツリーの中では
    -o で外を指すと、途中までの中身を誤って commit しない）
  - -o - では、確かめる前のものは流さないが、途中で切れたときは途中まで流れた後で終了コード 1 になる。
    出力先が端末なら止める（中身に端末の制御の並びが入りうるため）。-json を付けても JSON は出ない
  - 書いたファイルの権限は 0600（自分だけが読める）
  - 落とせるのは Slack に置かれたファイル（mode=hosted）だけ。外部のサービスのファイル・削除されたファイルは落とせない
  - 書き出したパスを stdout に出す（-json なら、パスとファイルの情報を JSON で出す）

例:
  slack thread -c ts,user,files C0123456789 1725000000.123456
  slack file F0123456789
  slack file -o ~/Downloads/資料.pptx F0123456789
  slack file -o - F0123456789 | file -
` + commonOptionsHelp + commonTailHelp + `  - ファイルを落とすときに限り、files.slack.com に d cookie を送る（トークンは送らない）。
    送るのは files.info が返した URL のうち、接続中のワークスペースのチーム ID とファイル ID がパスに入ったものだけ。
`

func cmdFile(args []string) error {
	var cfg config.Config
	var out string

	fs := newFlagSet("file")
	registerCommon(fs, &cfg)
	fs.StringVar(&out, "o", "", "書き出す先（- で stdout）")
	if done, err := parseArgs(fs, fileHelp, args); err != nil || done {
		return err
	}
	if err := checkNoTrailingFlags(fs, fs.Args()); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return &config.UsageError{Msg: "エラー: ファイル ID を 1 つ指定してください。\n使い方: slack file [オプション] <ファイルID>\n詳細:   slack file --help"}
	}
	id := fs.Arg(0)
	if !slack.ValidFileID(id) {
		return &config.UsageError{Msg: fmt.Sprintf("エラー: ファイル ID の形ではありません: %q（F で始まる英大文字と数字。history などの -c files で出る）", id)}
	}

	// 中身は他の利用者が上げたもので、端末の制御の並び（ESC）を含みうる。端末にそのまま流さない（curl と同じ）。
	if out == "-" && isTerminal(os.Stdout) {
		return &config.UsageError{Msg: "エラー: -o - の出力先が端末です。ファイルにリダイレクトするか、パイプで渡してください"}
	}

	// 書き出す先は、Slack に問い合わせる前に決めて確かめる（既にあるなら何も送らずに止める）。
	target := ""
	if out != "-" {
		var err error
		if target, err = resolveTarget(out, id); err != nil {
			return err
		}
	}

	sess, err := openSession(cfg)
	if err != nil {
		return err
	}
	ctx := context.Background()
	f, err := sess.Client.FileInfo(ctx, id)
	if err != nil {
		return err
	}
	if target != "" && isDir(out) {
		target = filepath.Join(out, defaultFileName(f))
		if err := ensureAbsent(target); err != nil {
			return err
		}
	} else if out == "" {
		target = defaultFileName(f)
		if err := ensureAbsent(target); err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "ファイル: %s（%s）\n", displayName(f), id)

	if out == "-" {
		return sess.DownloadFile(ctx, f, os.Stdout)
	}
	if err := downloadToPath(target, f.ID, func(w io.Writer) error { return sess.DownloadFile(ctx, f, w) }); err != nil {
		return err
	}
	if cfg.JSON {
		b, err := json.MarshalIndent(struct {
			Path string      `json:"path"`
			File *slack.File `json:"file"`
		}{target, f}, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	}
	fmt.Println(target)
	return nil
}

// resolveTarget は -o から書き出す先を決める。ディレクトリのときは名前がファイルの情報で決まるので、ここでは out をそのまま返す。
func resolveTarget(out, id string) (string, error) {
	if out == "" || isDir(out) {
		return out, nil
	}
	return out, ensureAbsent(out)
}

func isDir(p string) bool {
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// ensureAbsent は p に何も無いことを確かめる（symlink も「ある」に数える）。最後の判定は downloadToPath の os.Link が持つ。
func ensureAbsent(p string) error {
	if _, err := os.Lstat(p); err == nil {
		return &config.UsageError{Msg: fmt.Sprintf("エラー: %s は既にあります。上書きしないので、-o で別の名前を指定してください", p)}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// extPattern は defaultFileName に残す拡張子（英数字だけ）。
var extPattern = regexp.MustCompile(`^[A-Za-z0-9]{1,10}$`)

// defaultFileName は -o を付けないときの名前「ファイルID.拡張子」。
//
// 🚨 Slack で付いた名前をそのまま使わない。名前は他の利用者が付けたもので、CLAUDE.md・Makefile のような、置かれると
// 別の道具が読みに来る名前にもできる。拡張子だけを英数字に限って残す。
func defaultFileName(f *slack.File) string {
	name := f.ID
	if i := strings.LastIndex(f.Name, "."); i >= 0 && extPattern.MatchString(f.Name[i+1:]) {
		name += "." + f.Name[i+1:]
	}
	return name
}

// displayName は stderr に出す元の名前。制御文字と書式の文字（RTL の上書きなど、表示を偽れるもの）を落とす。
func displayName(f *slack.File) string {
	name := f.Name
	if name == "" {
		name = f.Title
	}
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
}

// isTerminal は f が端末かを返す。キャラクタデバイスのうち /dev/null は端末に数えない（出力を捨てるときに止めないため）。
func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	if err != nil {
		return false
	}
	null, err := os.Stat(os.DevNull)
	if err != nil {
		null = nil // /dev/null を読めなければ、キャラクタデバイスは全部止める
	}
	return isTerminalInfo(st, null)
}

func isTerminalInfo(st, null os.FileInfo) bool {
	if st.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	return null == nil || !os.SameFile(st, null)
}

// downloadToPath は target と同じディレクトリの一時ファイルに download で書き、全部書けたら os.Link で target に名前を付ける。
//
// 🚨 os.Rename で名前を付けない。Rename は既にあるファイルを黙って置き換えるので、確かめてから付けるまでの間に
// 別のプロセスが作ったファイルを消す。Link は target があれば失敗する。
//
// Ctrl-C などのシグナルは main の auth.InstallCleanupOnSignal に任せ、一時ファイル（.slack-file-<ID>-*.part）は残る。
// 自前でシグナルを受けて消す形は採らない（issue 008 の敵対的レビュー 2 周目）: ライブラリの後片付けを外す間は、後片付けの最中に Chrome の一時コピーを
// 作る経路を止める守り（chromecookie の Workspace.shutdownCleanups が立てる closing）が効かず、外す・戻す間にシグナルを落とす窓もできる。
// 後片付けの一覧に任意のファイルを登録できるようになれば、そこへ載せる形で再評価する。
func downloadToPath(target, id string, download func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(target), ".slack-file-"+id+"-*.part")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	err = download(tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Link(tmpName, target); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return &config.UsageError{Msg: fmt.Sprintf("エラー: %s は既にあります（落としている間に作られた）。上書きしないので、-o で別の名前を指定してください", target)}
		}
		// 上書きしないために、名前はハードリンクで付ける。FAT・exFAT や一部のネットワークのドライブはハードリンクを作れない
		return fmt.Errorf("%s に名前を付けられませんでした（ハードリンクを作れない場所かもしれません。-o で別の場所を指定してください）: %w", target, err)
	}
	return nil
}
