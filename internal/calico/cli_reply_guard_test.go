package calico

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type panicIfReadReader struct{}

func (panicIfReadReader) Read([]byte) (int, error) {
	panic("unexpected Read on non-inspectable reader")
}

func TestParseReplyGuardsNormalCompatibility(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		args     []string
		in       io.Reader
		tty      bool
		wantText string
		wantOpts []string
	}{
		{
			name:     "quoted multi-word text",
			args:     []string{"hello world"},
			tty:      true,
			wantText: "hello world",
		},
		{
			name:     "unquoted plain prose",
			args:     []string{"hello", "world"},
			tty:      true,
			wantText: "hello world",
		},
		{
			name:     "positional text before quoted opt",
			args:     []string{"body", "--opt", "A B"},
			tty:      true,
			wantText: "body",
			wantOpts: []string{"A B"},
		},
		{
			name:     "quoted opt before positional text",
			args:     []string{"--opt", "A B", "body"},
			tty:      true,
			wantText: "body",
			wantOpts: []string{"A B"},
		},
		{
			name:     "leading and trailing flags around single positional text",
			args:     []string{"--re", "t10", "body text", "--opt", "A B", "--no-copy-open"},
			tty:      true,
			wantText: "body text",
			wantOpts: []string{"A B"},
		},
		{
			name:     "piped stdin with quoted opt and no positional args",
			args:     []string{"--opt", "A B"},
			in:       strings.NewReader("hi from pipe"),
			tty:      false,
			wantText: "hi from pipe",
			wantOpts: []string{"A B"},
		},
		{
			name:     "piped stdin with quoted opt and explicit dash",
			args:     []string{"--opt", "A B", "-"},
			in:       strings.NewReader("hi from dash"),
			tty:      false,
			wantText: "hi from dash",
			wantOpts: []string{"A B"},
		},
		{
			name:     "double dash before literal text",
			args:     []string{"--opt", "A B", "--", "literal body"},
			tty:      true,
			wantText: "literal body",
			wantOpts: []string{"A B"},
		},
		{
			name:     "double dash with multiple words",
			args:     []string{"--", "hello", "world"},
			tty:      true,
			wantText: "hello world",
		},
		{
			name:     "dash prefixed bullet token inside single positional segment",
			args:     []string{"summary", "- item 1"},
			tty:      true,
			wantText: "summary - item 1",
		},
		{
			name:     "empty strings.Reader with non-tty positional text",
			args:     []string{"--opt", "A B", "body"},
			in:       strings.NewReader(""),
			tty:      false,
			wantText: "body",
			wantOpts: []string{"A B"},
		},
		{
			name:     "whitespace-only strings.Reader with non-tty positional text",
			args:     []string{"--opt", "A B", "body"},
			in:       strings.NewReader("   \n\t "),
			tty:      false,
			wantText: "body",
			wantOpts: []string{"A B"},
		},
		{
			name:     "empty bytes.Buffer with non-tty positional text",
			args:     []string{"--opt", "A B", "body"},
			in:       bytes.NewBuffer(nil),
			tty:      false,
			wantText: "body",
			wantOpts: []string{"A B"},
		},
		{
			name:     "tty mode ignores unread in-memory reader",
			args:     []string{"--opt", "A B", "body"},
			in:       strings.NewReader("ignored"),
			tty:      true,
			wantText: "body",
			wantOpts: []string{"A B"},
		},
		{
			name:     "custom non-inspectable reader is never read when positional text exists",
			args:     []string{"--opt", "A B", "body"},
			in:       panicIfReadReader{},
			tty:      false,
			wantText: "body",
			wantOpts: []string{"A B"},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body, err := parseReply(tc.args, tc.in, tc.tty)
			if err != nil {
				t.Fatalf("parseReply(%v): unexpected error: %v", tc.args, err)
			}
			if body["text"] != tc.wantText {
				t.Fatalf("text = %q, want %q", body["text"], tc.wantText)
			}
			gotOpts, _ := body["options"].([]string)
			if !slices.Equal(gotOpts, tc.wantOpts) {
				t.Fatalf("options = %v, want %v", gotOpts, tc.wantOpts)
			}
		})
	}

	// --help still returns flag.ErrHelp even alongside stray words.
	if _, err := parseReply([]string{"--opt", "a", "b", "--help"}, nil, true); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseReply --help err = %v, want flag.ErrHelp", err)
	}
}

func TestParseReplyRejectsMixedDashMarker(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		args     []string
		in       io.Reader
		tty      bool
		wantSubs []string
	}{
		{
			name:     "unquoted opt value before dash with piped stdin",
			args:     []string{"--opt", "按钮", "拆开", "-"},
			in:       strings.NewReader("真实正文"),
			tty:      false,
			wantSubs: []string{"\"-\"", "--opt", "拆开", "quotes"},
		},
		{
			name:     "unquoted opt value before dash even on tty",
			args:     []string{"--opt", "按钮", "拆开", "-"},
			in:       nil,
			tty:      true,
			wantSubs: []string{"\"-\"", "--opt", "拆开", "quotes"},
		},
		{
			name:     "unquoted topic value before dash",
			args:     []string{"--topic", "发布", "计划", "-"},
			in:       nil,
			tty:      true,
			wantSubs: []string{"\"-\"", "--topic", "计划", "quotes"},
		},
		{
			name:     "stray word before dash without flag",
			args:     []string{"stray", "-"},
			in:       nil,
			tty:      true,
			wantSubs: []string{"\"-\"", "stray", "quotes"},
		},
		{
			name:     "dash before stray word",
			args:     []string{"-", "stray"},
			in:       nil,
			tty:      true,
			wantSubs: []string{"\"-\"", "stray"},
		},
		{
			name:     "duplicate dash markers",
			args:     []string{"-", "-"},
			in:       nil,
			tty:      true,
			wantSubs: []string{"\"-\""},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseReply(tc.args, tc.in, tc.tty)
			if err == nil {
				t.Fatalf("parseReply(%v) succeeded, want error", tc.args)
			}
			msg := err.Error()
			for _, sub := range tc.wantSubs {
				if !strings.Contains(msg, sub) {
					t.Fatalf("error %q missing %q", msg, sub)
				}
			}
		})
	}
}

func TestParseReplyRejectsSplitPositionalAcrossFlags(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		args     []string
		in       io.Reader
		tty      bool
		wantSubs []string
	}{
		{
			name:     "unquoted opt leaked before second opt and body",
			args:     []string{"--opt", "按钮", "拆开", "--opt", "选项二", "真实正文"},
			tty:      true,
			wantSubs: []string{"split across flags", "--opt", "拆开", "quotes"},
		},
		{
			name:     "unquoted opt leaked before topic and body",
			args:     []string{"--opt", "按钮", "拆开", "--topic", "主题", "真实正文"},
			tty:      true,
			wantSubs: []string{"split across flags", "--opt", "拆开", "quotes"},
		},
		{
			name:     "unquoted topic leaked before opt and body",
			args:     []string{"--topic", "项目", "进展", "--opt", "继续", "真实正文"},
			tty:      true,
			wantSubs: []string{"split across flags", "--topic", "进展", "quotes"},
		},
		{
			name:     "inline equals opt leaked before next opt and body",
			args:     []string{"--opt=按钮", "拆开", "--opt=选项二", "真实正文"},
			tty:      true,
			wantSubs: []string{"split across flags", "--opt", "拆开", "quotes"},
		},
		{
			name:     "body before trailing unquoted opt",
			args:     []string{"真实正文", "--opt", "按钮", "拆开"},
			tty:      true,
			wantSubs: []string{"split across flags", "--opt", "拆开", "quotes"},
		},
		{
			name:     "unquoted opt leaked before double-dash body",
			args:     []string{"--opt", "按钮", "拆开", "--", "真实正文"},
			tty:      true,
			wantSubs: []string{"split across flags", "--opt", "拆开", "quotes"},
		},
		{
			name:     "unquoted opt leaked before second opt and dash stdin marker",
			args:     []string{"--opt", "按钮", "拆开", "--opt", "选项二", "-"},
			in:       strings.NewReader("真实正文"),
			tty:      false,
			wantSubs: []string{"split across flags", "--opt", "拆开"},
		},
		{
			name:     "positional text split across bool flag",
			args:     []string{"part1", "--no-copy-open", "part2"},
			tty:      true,
			wantSubs: []string{"split across flags", "--no-copy-open"},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseReply(tc.args, tc.in, tc.tty)
			if err == nil {
				t.Fatalf("parseReply(%v) succeeded, want error", tc.args)
			}
			msg := err.Error()
			for _, sub := range tc.wantSubs {
				if !strings.Contains(msg, sub) {
					t.Fatalf("error %q missing %q", msg, sub)
				}
			}
		})
	}
}

func TestParseReplyRejectsSilentlyDiscardingUnreadStdin(t *testing.T) {
	t.Parallel()

	t.Run("in-memory readers", func(t *testing.T) {
		t.Parallel()

		sr := strings.NewReader("真实正文")
		if _, err := parseReply([]string{"--opt", "按钮", "拆开"}, sr, false); err == nil {
			t.Fatalf("expected error for unread strings.Reader")
		} else if !strings.Contains(err.Error(), "stdin") || !strings.Contains(err.Error(), "--opt") {
			t.Fatalf("unexpected strings.Reader error: %v", err)
		}
		if sr.Len() != len("真实正文") {
			t.Fatalf("strings.Reader offset mutated: rem=%d", sr.Len())
		}

		buf := bytes.NewBufferString("真实正文")
		if _, err := parseReply([]string{"--opt", "按钮", "拆开"}, buf, false); err == nil {
			t.Fatalf("expected error for unread bytes.Buffer")
		}
		if buf.Len() != len("真实正文") {
			t.Fatalf("bytes.Buffer mutated: rem=%d", buf.Len())
		}

		br := bytes.NewReader([]byte("真实正文"))
		if _, err := parseReply([]string{"positional body"}, br, false); err == nil {
			t.Fatalf("expected error for unread bytes.Reader")
		}
		if br.Len() != len("真实正文") {
			t.Fatalf("bytes.Reader offset mutated: rem=%d", br.Len())
		}

		bfr := bufio.NewReader(strings.NewReader("真实正文"))
		if _, err := bfr.Peek(1); err != nil {
			t.Fatal(err)
		}
		if _, err := parseReply([]string{"--opt", "按钮", "拆开"}, bfr, false); err == nil {
			t.Fatalf("expected error for buffered bufio.Reader")
		}
	})

	t.Run("regular file heredoc non-empty rejected and empty allowed", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		// Non-empty regular file (bash/zsh heredoc or < file): must reject without advancing offset.
		heredocPath := filepath.Join(dir, "heredoc.txt")
		if err := os.WriteFile(heredocPath, []byte("来自 heredoc 的真实正文\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(heredocPath)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()

		_, err = parseReply([]string{"--opt", "按钮", "拆开"}, f, false)
		if err == nil {
			t.Fatalf("expected error for non-empty regular file stdin alongside positional text")
		}
		if !strings.Contains(err.Error(), "stdin") || !strings.Contains(err.Error(), "--opt") {
			t.Fatalf("unexpected regular-file error: %v", err)
		}
		pos, err := f.Seek(0, io.SeekCurrent)
		if err != nil || pos != 0 {
			t.Fatalf("regular file offset = (%d, %v), want (0, nil)", pos, err)
		}

		// Same regular file with properly quoted --opt and no positional text succeeds and reads full body.
		body, err := parseReply([]string{"--opt", "按钮 拆开"}, f, false)
		if err != nil {
			t.Fatalf("valid heredoc reply failed: %v", err)
		}
		if body["text"] != "来自 heredoc 的真实正文\n" {
			t.Fatalf("heredoc text = %q", body["text"])
		}

		// After reading to EOF, same regular file has 0 remaining bytes and must NOT reject positional reply.
		bodyAfterEOF, err := parseReply([]string{"--opt", "A B", "positional"}, f, false)
		if err != nil || bodyAfterEOF["text"] != "positional" {
			t.Fatalf("regular file at EOF failed: body=%+v err=%v", bodyAfterEOF, err)
		}

		// 0-byte regular file must NOT reject positional reply.
		emptyPath := filepath.Join(dir, "empty.txt")
		if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		ef, err := os.Open(emptyPath)
		if err != nil {
			t.Fatal(err)
		}
		defer ef.Close()
		if body, err := parseReply([]string{"--opt", "A B", "hello"}, ef, false); err != nil || body["text"] != "hello" {
			t.Fatalf("empty regular file failed: body=%+v err=%v", body, err)
		}

		// Whitespace-only regular file must NOT reject positional reply.
		wsPath := filepath.Join(dir, "ws.txt")
		if err := os.WriteFile(wsPath, []byte("  \n\t \n"), 0o600); err != nil {
			t.Fatal(err)
		}
		wf, err := os.Open(wsPath)
		if err != nil {
			t.Fatal(err)
		}
		defer wf.Close()
		if body, err := parseReply([]string{"--opt", "A B", "hello"}, wf, false); err != nil || body["text"] != "hello" {
			t.Fatalf("whitespace-only regular file failed: body=%+v err=%v", body, err)
		}
	})

	t.Run("real os.Pipe non-blocking open empty, closed empty, and buffered data", func(t *testing.T) {
		t.Parallel()

		// 1) Open empty pipe (writer NOT closed): MUST NOT block and MUST succeed for positional reply.
		rOpen, wOpen, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer rOpen.Close()
		defer wOpen.Close()

		done := make(chan error, 1)
		go func() {
			body, err := parseReply([]string{"--opt", "A B", "hello"}, rOpen, false)
			if err == nil && body["text"] != "hello" {
				err = errors.New("unexpected body text")
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("open empty pipe failed: %v", err)
			}
		case <-time.After(1 * time.Second):
			t.Fatalf("parseReply blocked on open empty pipe!")
		}

		// 2) Closed empty pipe (EOF, 0 bytes): MUST succeed for positional reply.
		rClosed, wClosed, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		_ = wClosed.Close()
		defer rClosed.Close()
		if body, err := parseReply([]string{"--opt", "A B", "hello"}, rClosed, false); err != nil || body["text"] != "hello" {
			t.Fatalf("closed empty pipe failed: body=%+v err=%v", body, err)
		}

		// 3) Pipe with buffered data (writer closed, simulating `echo hi | calico reply --opt 按钮 拆开`): MUST reject.
		rDataClosed, wDataClosed, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := wDataClosed.WriteString("真实管道正文\n"); err != nil {
			t.Fatal(err)
		}
		_ = wDataClosed.Close()
		defer rDataClosed.Close()

		if _, err := parseReply([]string{"--opt", "按钮", "拆开"}, rDataClosed, false); err == nil {
			t.Fatalf("expected error for pipe with unread data alongside positional text")
		} else if !strings.Contains(err.Error(), "stdin") || !strings.Contains(err.Error(), "--opt") {
			t.Fatalf("unexpected pipe error: %v", err)
		}

		// Same buffered pipe with properly quoted --opt and no positional text succeeds and reads full body.
		body, err := parseReply([]string{"--opt", "按钮 拆开"}, rDataClosed, false)
		if err != nil {
			t.Fatalf("valid piped reply failed: %v", err)
		}
		if body["text"] != "真实管道正文\n" {
			t.Fatalf("piped text = %q", body["text"])
		}

		// 4) Pipe with buffered data while writer is STILL OPEN: MUST reject without blocking.
		rDataOpen, wDataOpen, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := wDataOpen.WriteString("仍在写入的管道正文\n"); err != nil {
			t.Fatal(err)
		}
		defer rDataOpen.Close()
		defer wDataOpen.Close()

		openDataDone := make(chan error, 1)
		go func() {
			_, err := parseReply([]string{"--opt", "按钮", "拆开"}, rDataOpen, false)
			openDataDone <- err
		}()
		select {
		case err := <-openDataDone:
			if err == nil {
				t.Fatalf("expected error for open pipe with unread data")
			}
		case <-time.After(1 * time.Second):
			t.Fatalf("parseReply blocked on open pipe with buffered data!")
		}

		// 5) /dev/null (char device) with tty=false must NOT trigger unread stdin guard.
		if devNull, err := os.Open(os.DevNull); err == nil {
			defer devNull.Close()
			if body, err := parseReply([]string{"--opt", "A B", "hello"}, devNull, false); err != nil || body["text"] != "hello" {
				t.Fatalf("/dev/null failed: body=%+v err=%v", body, err)
			}
		}
	})
}

func TestCLIReplyRejectBeforeHubCallAndRouterDocQuoteReminder(t *testing.T) {
	var (
		hits     atomic.Int32
		mu       sync.Mutex
		lastBody map[string]any
	)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var decoded map[string]any
		_ = json.NewDecoder(r.Body).Decode(&decoded)
		mu.Lock()
		lastBody = decoded
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"entry":"e1"}`))
	}))
	defer ts.Close()

	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "token"), []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "addr"), []byte(ts.URL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CALICO_HOME", home)

	// Invalid invocations must fail locally and never POST to Hub.
	for _, args := range [][]string{
		{"--opt", "按钮", "拆开", "-"},
		{"--opt", "按钮", "拆开", "--opt", "选项二", "真实正文"},
	} {
		if err := cliReply(args); err == nil {
			t.Fatalf("cliReply(%v) succeeded, want error", args)
		}
	}

	origStdin := os.Stdin
	defer func() { os.Stdin = origStdin }()

	// End-to-end os.Stdin regular file (heredoc) with unquoted --opt must reject before Hub call.
	heredocPath := filepath.Join(home, "heredoc.txt")
	if err := os.WriteFile(heredocPath, []byte("heredoc body\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hf, err := os.Open(heredocPath)
	if err != nil {
		t.Fatal(err)
	}
	defer hf.Close()
	os.Stdin = hf
	if err := cliReply([]string{"--opt", "按钮", "拆开"}); err == nil {
		t.Fatalf("cliReply with unquoted --opt and heredoc os.Stdin succeeded, want error")
	}

	// End-to-end os.Stdin buffered pipe with unquoted --opt must reject before Hub call.
	rBuf, wBuf, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = wBuf.WriteString("piped body\n")
	_ = wBuf.Close()
	defer rBuf.Close()
	os.Stdin = rBuf
	if err := cliReply([]string{"--opt", "按钮", "拆开"}); err == nil {
		t.Fatalf("cliReply with unquoted --opt and piped os.Stdin succeeded, want error")
	}
	if hits.Load() != 0 {
		t.Fatalf("Hub received %d requests for rejected cliReply calls, want 0", hits.Load())
	}

	// Valid piped cliReply without positional args delivers the full piped body.
	if err := cliReply([]string{"--opt", "按钮 拆开"}); err != nil {
		t.Fatalf("valid piped cliReply failed: %v", err)
	}
	mu.Lock()
	gotText := lastBody["text"]
	mu.Unlock()
	if hits.Load() != 1 || gotText != "piped body\n" {
		t.Fatalf("valid piped cliReply: hits=%d text=%q", hits.Load(), gotText)
	}

	// Valid positional cliReply with an open empty os.Stdin pipe must succeed without blocking.
	rIdle, wIdle, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer rIdle.Close()
	defer wIdle.Close()
	os.Stdin = rIdle

	idleDone := make(chan error, 1)
	go func() {
		idleDone <- cliReply([]string{"--opt", "A B", "hello world"})
	}()
	select {
	case err := <-idleDone:
		if err != nil {
			t.Fatalf("cliReply with open empty os.Stdin pipe failed: %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("cliReply blocked on open empty os.Stdin pipe")
	}
	mu.Lock()
	gotIdleText := lastBody["text"]
	mu.Unlock()
	if hits.Load() != 2 || gotIdleText != "hello world" {
		t.Fatalf("open empty pipe cliReply: hits=%d text=%q", hits.Load(), gotIdleText)
	}
	os.Stdin = origStdin

	// ROUTER.md concisely reminds agents to quote spaced --opt/--topic values.
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	rb, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	checkRouterDocBudget(t, rb)
	doc := string(rb)
	if !strings.Contains(doc, "quote spaced `--opt`/`--topic`") {
		t.Fatalf("ROUTER.md missing concise --opt/--topic quoting reminder:\n%s", doc)
	}
	if !strings.Contains(doc, "- <<'EOF'") || !strings.Contains(doc, "backticks/`$`/multiline") {
		t.Fatalf("ROUTER.md missing single-quoted heredoc default and backtick/$/multiline warning:\n%s", doc)
	}
}

func TestReplyHelpAndHeredocVerbatimGuidance(t *testing.T) {
	t.Parallel()

	// 1. `calico reply --help` defaults to single-quoted heredoc stdin (- <<'EOF')
	//    and warns against double-quoted positional args for backticks / $ / multiline.
	var helpOut bytes.Buffer
	if _, _, err := parseReplyWithWarnAndOutput([]string{"--help"}, nil, true, &helpOut); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseReplyWithWarnAndOutput(--help) err = %v, want flag.ErrHelp", err)
	}
	helpText := helpOut.String()
	for _, want := range []string{
		"usage: calico reply [flags] - <<'EOF'",
		"calico reply [flags] \"short plain text\"",
		"single-quoted heredoc stdin (- <<'EOF')",
		"backticks (`), $, or multiple lines",
		"Example:",
		"-re string",
		"-opt value",
	} {
		if !strings.Contains(helpText, want) {
			t.Fatalf("calico reply --help missing %q:\n%s", want, helpText)
		}
	}

	// 2. Single-quoted heredoc stdin (`-` or omitted positional) preserves backticks,
	//    $VAR, $(cmd), and newlines verbatim without altering positional compatibility.
	rawBody := "Updated `ROUTER.md` and `cli.go`.\nChecked $HOME and $(uname) verbatim.\n"
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"explicit dash stdin", []string{"--re", "t42", "--opt", "Ship it", "-"}},
		{"implicit piped stdin", []string{"--re", "t42", "--opt", "Ship it"}},
	} {
		body, err := parseReply(tc.args, strings.NewReader(rawBody), false)
		if err != nil {
			t.Fatalf("%s: parseReply failed: %v", tc.name, err)
		}
		if body["text"] != rawBody {
			t.Fatalf("%s: text = %q, want verbatim %q", tc.name, body["text"], rawBody)
		}
	}

	// 3. README.md CLI reference reflects the heredoc default.
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	if !strings.Contains(string(body), "calico reply [--re ID]") || !strings.Contains(string(body), "- <<'EOF'") {
		t.Fatal("README.md CLI reference missing heredoc calico reply example")
	}
}
