package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Felix-LeeSM/flick-drop/internal/clientcrypto"
	"github.com/Felix-LeeSM/flick-drop/internal/flickcli"
)

// A test that forgets -server must hit a closed port, never the developer's $FLICK_SERVER or localhost:8080.
func TestMain(m *testing.M) {
	os.Setenv("FLICK_SERVER", "http://127.0.0.1:1")
	os.Unsetenv("FLICK_URL")
	// A test must never prompt on the terminal of the developer running it.
	openTerminal = func() (*os.File, *os.File, error) { return nil, nil, errors.New("no terminal in tests") }
	os.Exit(m.Run())
}

// mustSeal encrypts plaintext the way a sender does, to a recipient string. It
// may run off the test goroutine, where t.Fatal must not be called.
func mustSeal(recipient, plaintext string) []byte {
	var buf bytes.Buffer
	w, err := clientcrypto.EncryptToRecipient(&buf, recipient)
	if err != nil {
		panic(err)
	}
	if _, err := w.Write([]byte(plaintext)); err != nil {
		panic(err)
	}
	if err := w.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func sealForTest(t *testing.T, recipient, plaintext string) []byte {
	t.Helper()
	return mustSeal(recipient, plaintext)
}

// freshReceiverForTest is a device about to join: the recipient it publishes
// and the way back to what was sent to it.
func freshReceiverForTest(t *testing.T) (recipient string, open func([]byte) ([]byte, error)) {
	t.Helper()
	identity, err := clientcrypto.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return clientcrypto.RecipientStringOf(identity), func(raw []byte) ([]byte, error) {
		r, err := clientcrypto.DecryptWith(bytes.NewReader(raw), identity)
		if err != nil {
			return nil, err
		}
		return io.ReadAll(r)
	}
}

// oneJSONObject fails unless text is exactly one JSON object.
func oneJSONObject(t *testing.T, text string) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	var out map[string]any
	if err := decoder.Decode(&out); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, text)
	}
	if decoder.More() {
		t.Errorf("stdout carries more than one JSON object: %q", text)
	}
	return out
}

func newOpenFlags() *flag.FlagSet {
	flags := flag.NewFlagSet("flick open", flag.ContinueOnError)
	flags.String("output", "", "")
	flags.String("output-dir", ".", "")
	flags.String("url", "", "")
	return flags
}

func newSendFlags() *flag.FlagSet {
	flags := flag.NewFlagSet("flick send", flag.ContinueOnError)
	flags.String("file", "", "")
	flags.Bool("passphrase", false, "")
	flags.Duration("ttl", time.Hour, "")
	flags.String("url", "", "")
	flags.Bool("json", false, "")
	return flags
}

func TestHoistFlagsMovesFlagsAheadOfPositionalArguments(t *testing.T) {
	withTimeout(t, 30*time.Second)
	flags := newOpenFlags()
	args := []string{"https://example.com/s/abc#key=x", "-output-dir", "out"}

	hoisted := hoistFlags(flags, args)

	want := []string{"-output-dir", "out", "https://example.com/s/abc#key=x"}
	if !slices.Equal(hoisted, want) {
		t.Fatalf("hoistFlags = %q, want %q", hoisted, want)
	}
	if err := flags.Parse(hoisted); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if flags.NArg() != 1 {
		t.Errorf("NArg = %d, want 1", flags.NArg())
	}
	if got := flags.Lookup("output-dir").Value.String(); got != "out" {
		t.Errorf("output-dir = %q, want out", got)
	}
}

func TestHoistFlagsKeepsBoolFlagsSeparateFromTheirNeighbour(t *testing.T) {
	withTimeout(t, 30*time.Second)
	flags := newSendFlags()

	hoisted := hoistFlags(flags, []string{"my secret", "-passphrase", "-ttl", "30m"})

	if err := flags.Parse(hoisted); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if flags.NArg() != 1 || flags.Arg(0) != "my secret" {
		t.Errorf("args = %q, want [\"my secret\"]", flags.Args())
	}
	if flags.Lookup("passphrase").Value.String() != "true" {
		t.Error("-passphrase was not set")
	}
	if got := flags.Lookup("ttl").Value.String(); got != "30m0s" {
		t.Errorf("ttl = %q, want 30m0s", got)
	}
}

func TestHoistFlagsHandlesInlineValues(t *testing.T) {
	withTimeout(t, 30*time.Second)
	flags := newOpenFlags()

	hoisted := hoistFlags(flags, []string{"abc123", "--output-dir=out"})

	if err := flags.Parse(hoisted); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if flags.NArg() != 1 || flags.Arg(0) != "abc123" {
		t.Errorf("args = %q, want [abc123]", flags.Args())
	}
	if got := flags.Lookup("output-dir").Value.String(); got != "out" {
		t.Errorf("output-dir = %q, want out", got)
	}
}

func TestHoistFlagsPreservesTheDoubleDashTerminator(t *testing.T) {
	withTimeout(t, 30*time.Second)
	flags := newSendFlags()

	hoisted := hoistFlags(flags, []string{"--", "-my-secret-text"})

	if !slices.Contains(hoisted, "--") {
		t.Fatalf("hoistFlags dropped the -- terminator: %q", hoisted)
	}
	if err := flags.Parse(hoisted); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if flags.NArg() != 1 || flags.Arg(0) != "-my-secret-text" {
		t.Errorf("args = %q, want [-my-secret-text]", flags.Args())
	}
}

func TestHoistFlagsLeavesUnknownFlagsForParseToReject(t *testing.T) {
	withTimeout(t, 30*time.Second)
	flags := newOpenFlags()

	hoisted := hoistFlags(flags, []string{"abc123", "-nope"})

	if err := flags.Parse(hoisted); err == nil {
		t.Error("an unknown flag was accepted")
	}
}

func TestReadTextTakesASingleArgument(t *testing.T) {
	withTimeout(t, 30*time.Second)
	text, err := readText([]string{"sk-live-value"}, 0)
	if err != nil {
		t.Fatalf("readText: %v", err)
	}
	if text != "sk-live-value" {
		t.Errorf("text = %q", text)
	}
}

func TestReadTextRejectsMultipleArguments(t *testing.T) {
	withTimeout(t, 30*time.Second)
	if _, err := readText([]string{"one", "two"}, 0); err == nil {
		t.Error("accepted two positional arguments")
	}
}

func TestReadTextKeepsPipedStdinByteExact(t *testing.T) {
	withTimeout(t, 30*time.Second)
	for _, piped := range []string{"sk-live-piped\n", "a\n\n", "line\r\n", "no newline"} {
		withStdin(t, piped, func() {
			text, err := readText(nil, 0)
			if err != nil {
				t.Fatalf("readText(%q): %v", piped, err)
			}
			if text != piped {
				t.Errorf("text = %q, want %q", text, piped)
			}
		})
	}
}

func TestReadTextRejectsEmptyOrBlankStdin(t *testing.T) {
	withTimeout(t, 30*time.Second)
	for _, piped := range []string{"", "\n", " \t\r\n"} {
		withStdin(t, piped, func() {
			if _, err := readText(nil, 0); err == nil {
				t.Errorf("accepted stdin %q", piped)
			}
		})
	}
}

func TestReadTextEnforcesInlineLimit(t *testing.T) {
	withTimeout(t, 30*time.Second)
	text, err := readText([]string{strings.Repeat("a", 10)}, 10)
	if err != nil {
		t.Fatalf("readText at limit: %v", err)
	}
	if len(text) != 10 {
		t.Errorf("len(text) = %d, want 10", len(text))
	}

	if _, err := readText([]string{strings.Repeat("a", 11)}, 10); err == nil {
		t.Error("accepted argument text over limit")
	}

	withStdin(t, strings.Repeat("b", 10), func() {
		text, err := readText(nil, 10)
		if err != nil {
			t.Fatalf("readText stdin at limit: %v", err)
		}
		if len(text) != 10 {
			t.Errorf("len(text) = %d, want 10", len(text))
		}
	})

	withStdin(t, strings.Repeat("b", 11), func() {
		_, err := readText(nil, 10)
		if err == nil || !strings.Contains(err.Error(), "-file -") {
			t.Errorf("stdin text over limit: err = %v, want one telling to resend with -file -", err)
		}
	})
}

func TestOpenFileInputReadsStdinForADash(t *testing.T) {
	withTimeout(t, 30*time.Second)
	withStdin(t, "\x00binary\nbytes", func() {
		file, name, err := openFileInput("-", "")
		if err != nil {
			t.Fatalf("openFileInput: %v", err)
		}
		defer file.Close()
		got, err := io.ReadAll(file)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if string(got) != "\x00binary\nbytes" || name != "stdin" {
			t.Errorf("got %q named %q, want the piped bytes named stdin", got, name)
		}
	})
}

func TestOpenFileInputNamesTheFileFromNameOrPath(t *testing.T) {
	withTimeout(t, 30*time.Second)
	path := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ path, name, want string }{
		{path, "", "notes.txt"},
		{path, "renamed.txt", "renamed.txt"},
		{path, "../../etc/passwd", "passwd"},
	}
	for _, c := range cases {
		file, name, err := openFileInput(c.path, c.name)
		if err != nil {
			t.Fatalf("openFileInput(%q, %q): %v", c.path, c.name, err)
		}
		file.Close()
		if name != c.want {
			t.Errorf("openFileInput(%q, %q) name = %q, want %q", c.path, c.name, name, c.want)
		}
	}
	withStdin(t, "x", func() {
		file, name, err := openFileInput("-", "dir.tgz")
		if err != nil {
			t.Fatalf("openFileInput stdin: %v", err)
		}
		file.Close()
		if name != "dir.tgz" {
			t.Errorf("stdin name = %q, want dir.tgz", name)
		}
	})
}

func TestNameWithoutFileIsRefused(t *testing.T) {
	withTimeout(t, 30*time.Second)
	for _, args := range [][]string{
		{"send", "-name", "x.txt", "text"},
		{"submit", "https://flick.example/r/abc#key=AGE-SECRET-KEY-1", "-name", "x.txt", "text"},
	} {
		if err := run(args); !errors.Is(err, errNameWithoutFile) {
			t.Errorf("run(%q) = %v, want errNameWithoutFile", args, err)
		}
	}
}

func TestSendRefusesAnUnreadableFileBeforeAnyRequest(t *testing.T) {
	withTimeout(t, 30*time.Second)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected", http.StatusTeapot)
	}))
	defer server.Close()

	missing := filepath.Join(t.TempDir(), "missing.bin")
	err := runSend(context.Background(), []string{"-server", server.URL, "-file", missing})

	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("runSend = %v, want the missing file error", err)
	}
	if got := requests.Load(); got != 0 {
		t.Errorf("server saw %d requests, want 0 before the file input is opened", got)
	}
}

func TestSendWithoutATerminalForThePassphraseMakesNoRequest(t *testing.T) {
	withTimeout(t, 30*time.Second)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected", http.StatusTeapot)
	}))
	defer server.Close()
	t.Setenv("FLICK_PASSPHRASE", "restored after the test")
	os.Unsetenv("FLICK_PASSPHRASE")

	withStdin(t, "piped payload", func() {
		err := runSend(context.Background(), []string{"-server", server.URL, "-passphrase"})
		if err == nil || !strings.Contains(err.Error(), "FLICK_PASSPHRASE") {
			t.Errorf("runSend = %v, want an error naming FLICK_PASSPHRASE", err)
		}
	})
	if got := requests.Load(); got != 0 {
		t.Errorf("server saw %d requests, want 0 before the passphrase is resolved", got)
	}
}

func TestFileNameOfKeepsOnlyTheBaseName(t *testing.T) {
	withTimeout(t, 30*time.Second)
	for input, want := range map[string]string{
		"/home/felix/secrets/report.pdf": "report.pdf",
		"report.pdf":                     "report.pdf",
		"./nested/dir/notes.txt":         "notes.txt",
		"/":                              "flick-file",
	} {
		if got := fileNameOf(input); got != want {
			t.Errorf("fileNameOf(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestPassphraseReadersUseTheEnvironmentInsteadOfPrompting(t *testing.T) {
	withTimeout(t, 30*time.Second)
	t.Setenv("FLICK_PASSPHRASE", "from the environment")

	first, err := readNewPassphrase()
	if err != nil {
		t.Fatalf("readNewPassphrase: %v", err)
	}
	second, err := readExistingPassphrase()
	if err != nil {
		t.Fatalf("readExistingPassphrase: %v", err)
	}
	if first != "from the environment" || second != "from the environment" {
		t.Errorf("passphrases = %q and %q", first, second)
	}
}

func TestPassphraseReadersRejectAnEmptyEnvironmentValue(t *testing.T) {
	withTimeout(t, 30*time.Second)
	t.Setenv("FLICK_PASSPHRASE", "")

	if _, err := readNewPassphrase(); err == nil {
		t.Error("readNewPassphrase accepted an empty FLICK_PASSPHRASE")
	}
	if _, err := readExistingPassphrase(); err == nil {
		t.Error("readExistingPassphrase accepted an empty FLICK_PASSPHRASE")
	}
}

func TestPromptHiddenAsksTheTerminalWhenStdinIsAPipe(t *testing.T) {
	withTimeout(t, 30*time.Second)
	original := openTerminal
	t.Cleanup(func() { openTerminal = original })
	asked := false
	openTerminal = func() (*os.File, *os.File, error) {
		asked = true
		return nil, nil, errors.New("no controlling terminal")
	}

	withStdin(t, "piped payload", func() {
		_, err := promptHidden("Passphrase: ")
		if !asked {
			t.Error("promptHidden did not look for the terminal when stdin was a pipe")
		}
		if err == nil || !strings.Contains(err.Error(), "FLICK_PASSPHRASE") {
			t.Errorf("err = %v, want one naming FLICK_PASSPHRASE", err)
		}
	})
}

func TestPromptHiddenRefusesATerminalPathThatIsNotATerminal(t *testing.T) {
	withTimeout(t, 30*time.Second)
	original := openTerminal
	t.Cleanup(func() { openTerminal = original })
	var opened *os.File
	openTerminal = func() (*os.File, *os.File, error) {
		f, err := os.Open(filepath.Join(t.TempDir(), "."))
		opened = f
		return f, f, err
	}

	withStdin(t, "piped payload", func() {
		if _, err := promptHidden("Passphrase: "); err == nil || !strings.Contains(err.Error(), "FLICK_PASSPHRASE") {
			t.Errorf("err = %v, want one naming FLICK_PASSPHRASE", err)
		}
	})
	if opened == nil {
		t.Fatal("promptHidden did not open the terminal path when stdin was a pipe")
	}
	if err := opened.Close(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("closing the non-terminal handle again: err = %v, want os.ErrClosed (promptHidden must close it)", err)
	}
}

func TestSendGeneratePassphraseLocksTheSecretWithThePrintedPassphrase(t *testing.T) {
	withTimeout(t, time.Minute)
	var wrapped string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/secrets" {
			http.NotFound(w, r)
			return
		}
		var req flickcli.CreateSecretRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode create request: %v", err)
		}
		wrapped = req.WrappedIdentity
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"0123456789abcdef0123456789abcdef","expires_at":"2026-12-06T00:00:00Z"}`))
	}))
	defer server.Close()
	unwraps := func(passphrase string) error {
		raw, err := base64.StdEncoding.DecodeString(wrapped)
		if err != nil {
			return err
		}
		_, err = clientcrypto.UnwrapIdentity(raw, passphrase)
		return err
	}

	stdout, stderr, err := captureOutput(t, func() error {
		return run([]string{"send", "-generate-passphrase", "-json", "-server", server.URL, "db password"})
	})
	if err != nil {
		t.Fatalf("run -json: %v (stderr %q)", err, stderr)
	}
	var result struct {
		Link       string `json:"link"`
		Model      string `json:"model"`
		Passphrase string `json:"passphrase"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, stdout)
	}
	if result.Model != "passphrase" || strings.Contains(result.Link, "#key=") {
		t.Errorf("model %q link %q, want a passphrase link without a fragment key", result.Model, result.Link)
	}
	if err := unwraps(result.Passphrase); err != nil {
		t.Errorf("-json passphrase %q does not unwrap the stored identity: %v", result.Passphrase, err)
	}

	stdout, stderr, err = captureOutput(t, func() error {
		return run([]string{"send", "-generate-passphrase", "-server", server.URL, "db password"})
	})
	if err != nil {
		t.Fatalf("run: %v (stderr %q)", err, stderr)
	}
	link := strings.TrimSuffix(stdout, "\n")
	if strings.Contains(link, "\n") || !strings.HasPrefix(link, server.URL) {
		t.Errorf("stdout = %q, want only the link", stdout)
	}
	_, printed, found := strings.Cut(stderr, "Passphrase: ")
	printed, _, _ = strings.Cut(printed, "\n")
	if !found {
		t.Fatalf("stderr %q does not name the passphrase", stderr)
	}
	if strings.Contains(stdout, printed) {
		t.Errorf("passphrase %q is on stdout %q", printed, stdout)
	}
	if err := unwraps(printed); err != nil {
		t.Errorf("stderr passphrase %q does not unwrap the stored identity: %v", printed, err)
	}
}

func TestSendGeneratePassphraseRefusesFlickPassphrase(t *testing.T) {
	withTimeout(t, 30*time.Second)
	t.Setenv("FLICK_PASSPHRASE", "typed elsewhere")
	err := run([]string{"send", "-generate-passphrase", "-server", "http://localhost:1", "x"})
	if err == nil || !strings.Contains(err.Error(), "FLICK_PASSPHRASE") {
		t.Errorf("err = %v, want a refusal naming FLICK_PASSPHRASE", err)
	}
}

func TestSendLiveRefusesGeneratePassphrase(t *testing.T) {
	withTimeout(t, 30*time.Second)
	err := run([]string{"send", "-live", "-generate-passphrase", "x"})
	if err == nil || !strings.Contains(err.Error(), "-generate-passphrase applies to a stored link, not to -live") {
		t.Errorf("err = %v, want -live to refuse -generate-passphrase", err)
	}
}

func TestDefaultServerPrefersFlickServerOverItsOlderName(t *testing.T) {
	withTimeout(t, 30*time.Second)
	for _, tc := range []struct{ server, oldName, want string }{
		{"https://new.example", "https://old.example", "https://new.example"},
		{"", "https://old.example/", "https://old.example"},
		{"new.example:8443", "", "https://new.example:8443"},
		{"", "", defaultAPIURL},
	} {
		t.Setenv("FLICK_SERVER", tc.server)
		t.Setenv("FLICK_URL", tc.oldName)
		if got, err := defaultServer(); err != nil || got != tc.want {
			t.Errorf("FLICK_SERVER=%q FLICK_URL=%q: defaultServer = %q, %v; want %q", tc.server, tc.oldName, got, err, tc.want)
		}
	}

	t.Setenv("FLICK_SERVER", "ftp://flick.example")
	if _, err := defaultServer(); err == nil || !strings.Contains(err.Error(), "FLICK_SERVER") {
		t.Errorf("err = %v, want the bad variable named", err)
	}
}

func TestNormalizeServerAddsHTTPSToABareHost(t *testing.T) {
	withTimeout(t, 30*time.Second)
	for raw, want := range map[string]string{
		"flick.example":             "https://flick.example",
		"flick.example:8443":        "https://flick.example:8443",
		" https://flick.example/ ":  "https://flick.example",
		"http://localhost:8080":     "http://localhost:8080",
		"http://flick.localhost":    "http://flick.localhost",
		"http://127.0.0.1:8080":     "http://127.0.0.1:8080",
		"http://[::1]:8080":         "http://[::1]:8080",
		"https://flick.example/app": "https://flick.example/app",
	} {
		if got, err := normalizeServer(raw); err != nil || got != want {
			t.Errorf("normalizeServer(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for raw, says := range map[string]string{
		"":                     "has no host",
		"ftp://flick.example":  "starts with ftp://; a server URL starts with https:// or http://",
		"https://":             "has no host",
		"http:///path":         "has no host",
		"http://flick.example": "plain http://",
		"http://192.168.0.10":  "plain http://",
	} {
		got, err := normalizeServer(raw)
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("normalizeServer(%q) = %q, %v; want an error saying %q", raw, got, err, says)
		}
	}
}

func TestCheckShareURLRefusesPlainHTTPToARemoteHost(t *testing.T) {
	withTimeout(t, 30*time.Second)
	for _, raw := range []string{"", "https://flick.example", "http://localhost:5173"} {
		if err := checkShareURL(raw); err != nil {
			t.Errorf("checkShareURL(%q) = %v; want nil", raw, err)
		}
	}
	if err := checkShareURL("http://flick.example"); err == nil || !strings.Contains(err.Error(), "plain http://") {
		t.Errorf("checkShareURL(remote http) = %v; want a plain http:// refusal", err)
	}
}

func TestServerFlagTakesEitherNameButNotBoth(t *testing.T) {
	withTimeout(t, 30*time.Second)
	t.Setenv("FLICK_SERVER", "")
	t.Setenv("FLICK_URL", "")
	parse := func(args ...string) (string, error) {
		flags := flag.NewFlagSet("test", flag.ContinueOnError)
		server := addServerFlag(flags, "")
		if err := flags.Parse(args); err != nil {
			t.Fatal(err)
		}
		return server.orDefault()
	}
	if got, err := parse("-server", "a.example"); err != nil || got != "https://a.example" {
		t.Errorf("-server = %q, %v", got, err)
	}
	if got, err := parse("-url", "http://b.localhost"); err != nil || got != "http://b.localhost" {
		t.Errorf("-url = %q, %v", got, err)
	}
	if got, err := parse(); err != nil || got != defaultAPIURL {
		t.Errorf("no flag = %q, %v; want the built-in default", got, err)
	}
	if _, err := parse("-server", "a.example", "-url", "b.example"); err == nil {
		t.Error("accepted -server and -url together")
	}
}

func TestSendLiveRejectsFlagsOnlyAStoredLinkUses(t *testing.T) {
	withTimeout(t, 30*time.Second)
	for _, args := range [][]string{
		{"-live", "-ttl", "1h", "payload"},
		{"-live", "-passphrase", "payload"},
		{"-live", "-share-url", "https://web.example", "payload"},
	} {
		err := runSend(context.Background(), args)
		if err == nil || !strings.Contains(err.Error(), args[1]+" applies to a stored link") {
			t.Errorf("send %v: err = %v, want %s refused", args, err, args[1])
		}
	}
	if err := runSend(context.Background(), []string{"-confirm", "auto", "payload"}); err == nil ||
		!strings.Contains(err.Error(), "-confirm applies only to -live") {
		t.Errorf("send -confirm without -live: err = %v", err)
	}
}

// The non-JSON sender keeps stdout to the bare code and tells the receiver both ways in.
func TestSendLiveNamesTheBrowserAndTerminalWaysIn(t *testing.T) {
	withTimeout(t, 30*time.Second)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/pipe/init":
			fmt.Fprint(w, `{"code":"305817","expires_in":180,"sender_token":"sender-token"}`)
		case "/api/pipe/wait":
			w.WriteHeader(http.StatusGone)
			fmt.Fprint(w, `{"error":{"code":"expired","message":"expired"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	stdout, stderr, _ := captureOutput(t, func() error {
		return runSend(context.Background(), []string{"-live", "-server", server.URL + "/", "-confirm", "auto", "payload"})
	})
	if stdout != "305817\n" {
		t.Errorf("stdout = %q, want only the code line", stdout)
	}
	receiveURL := server.URL + "/#code=305817"
	for _, want := range []string{
		"  Browser   " + receiveURL + "\n",
		"  Terminal  flick open '" + receiveURL + "'\n",
		"The code expires in 180 seconds. Nothing is stored on the server.\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want %q", stderr, want)
		}
	}
}

// A /#code= link names its own server, like a share link does.
func TestOpenReceivesALiveTransferFromACodeLinkAtItsOrigin(t *testing.T) {
	withTimeout(t, 30*time.Second)
	t.Setenv("FLICK_SERVER", "http://127.0.0.1:1")
	const payload = "live over a code link"
	server := relayWithReply(func(recipient string) (string, string, []byte) {
		return "text", "", mustSeal(recipient, payload)
	})
	defer server.Close()
	dir := t.TempDir()

	stdout, _, err := captureOutput(t, func() error {
		return run([]string{"open", server.URL + "/#code=305-817", "-output-dir", dir})
	})
	if err != nil {
		t.Fatalf("open <code link>: %v", err)
	}
	saved := strings.TrimSpace(stdout)
	if got := readFile(t, saved); got != payload {
		t.Errorf("saved %q, want the live payload", got)
	}
}

// cli/v0.3.0 scripts keep working, and the user learns the new form.
func TestOlderCommandNamesStillWorkAndPointToTheNewForm(t *testing.T) {
	withTimeout(t, 30*time.Second)
	t.Run("join", func(t *testing.T) {
		server := relayWithReply(func(recipient string) (string, string, []byte) {
			return "text", "", mustSeal(recipient, "joined")
		})
		defer server.Close()
		stdout, stderr, err := captureOutput(t, func() error {
			return run([]string{"join", "-url", server.URL, "-output-dir", t.TempDir(), "305817"})
		})
		if err != nil {
			t.Fatalf("join: %v", err)
		}
		if got := readFile(t, strings.TrimSpace(stdout)); got != "joined" {
			t.Errorf("saved %q", got)
		}
		if !strings.Contains(stderr, `flick: "flick join" is now "flick open"`) {
			t.Errorf("stderr = %q, want the pointer to flick open", stderr)
		}
	})
	t.Run("join refuses a share link", func(t *testing.T) {
		if err := runJoin(context.Background(), []string{"abc123"}); err == nil || !strings.Contains(err.Error(), "six digits") {
			t.Errorf("err = %v, want the code-only refusal", err)
		}
	})
	t.Run("live", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/pipe/init":
				fmt.Fprint(w, `{"code":"305817","expires_in":180,"sender_token":"sender-token"}`)
			case "/api/pipe/wait":
				w.WriteHeader(http.StatusGone)
				fmt.Fprint(w, `{"error":{"code":"expired","message":"expired"}}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()
		stdout, stderr, _ := captureOutput(t, func() error {
			return run([]string{"live", "-url", server.URL, "-confirm", "auto", "payload"})
		})
		if stdout != "305817\n" {
			t.Errorf("stdout = %q, want the code line a v0.3.0 script reads", stdout)
		}
		if !strings.Contains(stderr, `flick: "flick live" is now "flick send -live"`) {
			t.Errorf("stderr = %q, want the pointer to flick send -live", stderr)
		}
	})
}

func TestNewClientNamesTheCLIInItsUserAgent(t *testing.T) {
	withTimeout(t, 30*time.Second)
	original := version
	t.Cleanup(func() { version = original })
	version = "v9.9.9"
	var mu sync.Mutex
	agent := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		agent = r.Header.Get("User-Agent")
		mu.Unlock()
		fmt.Fprint(w, `{}`)
	}))
	defer server.Close()

	newClient(server.URL).Config(context.Background())
	mu.Lock()
	defer mu.Unlock()
	if agent != "flick-cli/v9.9.9" {
		t.Errorf("User-Agent = %q, want flick-cli/v9.9.9", agent)
	}
}

func TestRunRejectsAnUnknownCommand(t *testing.T) {
	withTimeout(t, 30*time.Second)
	if err := run([]string{"upload"}); err == nil {
		t.Error("accepted an unknown command")
	}
	if err := run(nil); err == nil {
		t.Error("accepted an empty command line")
	}
}

func TestClientVersionFallsBackToBuildInfo(t *testing.T) {
	withTimeout(t, 30*time.Second)
	if got := clientVersion(); got == "" {
		t.Error("clientVersion returned an empty string")
	}

	original := version
	t.Cleanup(func() { version = original })
	version = "v9.9.9"
	if got := clientVersion(); got != "v9.9.9" {
		t.Errorf("clientVersion = %q, want the stamped v9.9.9", got)
	}
}

func TestUsageNamesBothCommands(t *testing.T) {
	withTimeout(t, 30*time.Second)
	for _, needed := range []string{
		"flick send", "flick open", "flick request", "flick submit", "flick receive",
		"flick send -live", "flick open 305817", "#code=",
		"FLICK_SERVER", "FLICK_URL", "FLICK_PASSPHRASE", "-reveal", "-credential",
	} {
		if !strings.Contains(usage, needed) {
			t.Errorf("usage text does not mention %q", needed)
		}
	}
}

func TestRunLiveJSONKeepsStdoutToOneObject(t *testing.T) {
	withTimeout(t, 30*time.Second)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config":
			fmt.Fprint(w, `{"payload_inline_max_bytes":1044208,"max_file_bytes":268435456}`)
		case "/api/pipe/init":
			fmt.Fprint(w, `{"code":"305817","expires_in":180,"sender_token":"sender-token"}`)
		case "/api/pipe/wait":
			// The room ended before any device joined.
			w.WriteHeader(http.StatusGone)
			fmt.Fprint(w, `{"error":{"code":"expired","message":"expired"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	stdout, stderr, err := captureOutput(t, func() error {
		return runSend(context.Background(), []string{"-live", "-server", server.URL, "-json", "-confirm", "auto", "payload"})
	})
	if err == nil {
		t.Fatal("an ended room reported success")
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing but the final JSON object", stdout)
	}
	if !strings.Contains(stderr, "305817") {
		t.Errorf("stderr = %q, want the code a script needs before the transfer ends", stderr)
	}
}

func TestReportOpenedResultKeepsStdoutToOneObject(t *testing.T) {
	withTimeout(t, 30*time.Second)
	cred := flickcli.Credential{Type: "login", Fields: []flickcli.CredentialField{
		{ID: "password", Label: "Password", Value: "hunter2", Secret: true},
	}}

	stdout, _, err := captureOutput(t, func() error {
		return reportOpenedResult(flickcli.OpenResult{Kind: "text", Credential: &cred, WrittenPath: "out.txt"}, false, true,
			map[string]any{"code": "305817"})
	})
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	decoder := json.NewDecoder(strings.NewReader(stdout))
	var out map[string]any
	if err := decoder.Decode(&out); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, stdout)
	}
	if decoder.More() {
		t.Errorf("stdout carried more than one JSON object: %q", stdout)
	}
	if out["code"] != "305817" || out["saved"] != "out.txt" || strings.Contains(stdout, "hunter2") {
		t.Errorf("stdout = %s, want the code and saved path without the secret value", stdout)
	}

	plain, _, err := captureOutput(t, func() error {
		return reportOpenedResult(flickcli.OpenResult{Kind: "text", Plaintext: []byte("value"), WrittenPath: "out.txt"}, false, false, nil)
	})
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	if plain != "out.txt\n" {
		t.Errorf("human stdout = %q, want only the saved path", plain)
	}
}

func TestPromptLivePickReturnsAtOnceWhenCancelled(t *testing.T) {
	withTimeout(t, 30*time.Second)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdin
	os.Stdin = reader
	t.Cleanup(func() {
		os.Stdin = original
		reader.Close()
		writer.Close()
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	started := time.Now()
	_, stderr, err := captureOutput(t, func() error {
		// Nothing is ever written to the pipe, so only the context can end this prompt.
		_, err := promptLivePick(ctx, []flickcli.PipePending{{VerifyCode: "482", Device: "phone"}})
		if !errors.Is(err, context.Canceled) {
			return fmt.Errorf("promptLivePick returned %v, want context.Canceled", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Errorf("the cancelled prompt took %s", took)
	}
	if !strings.Contains(stderr, "482") {
		t.Errorf("stderr = %q, want the waiting row", stderr)
	}
	// The line reader is still on the line; give it the Enter nobody typed.
	fmt.Fprintln(writer)
}

func TestReportOpenedSaysAFileIsSavedUnderReveal(t *testing.T) {
	withTimeout(t, 30*time.Second)
	stdout, stderr, err := captureOutput(t, func() error {
		return reportOpened(flickcli.OpenResult{Kind: "file", WrittenPath: "notes.txt"}, true)
	})
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	if stdout != "notes.txt\n" {
		t.Errorf("stdout = %q, want only the saved path", stdout)
	}
	if !strings.Contains(stderr, "saved, not revealed") {
		t.Errorf("stderr = %q, want the note that a file is saved under -reveal", stderr)
	}
}

// The sender side end to end: a device joins, -confirm auto picks it, and the
// relay receives bytes only that device can decrypt.
func TestRunLiveSendsToTheFirstDeviceAndPrintsOneJSONObject(t *testing.T) {
	withTimeout(t, 30*time.Second)
	const payload = "live payload"
	recipient, open := freshReceiverForTest(t)
	var mu sync.Mutex
	selected := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/pipe/send" && r.Header.Get("X-Flick-Pipe-Sender") != "sender-token" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/config":
			fmt.Fprint(w, `{"payload_inline_max_bytes":1044208,"max_file_bytes":268435456}`)
		case "/api/pipe/init":
			fmt.Fprint(w, `{"code":"305817","expires_in":180,"sender_token":"sender-token"}`)
		case "/api/pipe/wait":
			if !selected {
				fmt.Fprintf(w, `{"status":"waiting","version":1,"connections":[{"connection_id":"c1","index":1,"verify_code":"482","device":"phone","recipient":%q,"connected_seconds":1}]}`, recipient)
				return
			}
			fmt.Fprintf(w, `{"status":"ready","version":2,"recipient":%q,"connections":[]}`, recipient)
		case "/api/pipe/select":
			selected = true
			fmt.Fprint(w, `{"status":"selected"}`)
		case "/api/pipe/send":
			raw, err := io.ReadAll(r.Body)
			got, openErr := open(raw)
			if err != nil || openErr != nil || string(got) != payload || r.Header.Get("Flick-Kind") != "text" {
				t.Errorf("the relay got a %d-byte %q stream it could not turn into the payload (err %v, open %v)",
					len(raw), r.Header.Get("Flick-Kind"), err, openErr)
				http.Error(w, "bad stream", http.StatusBadRequest)
				return
			}
			fmt.Fprintf(w, `{"status":"completed","bytes_transferred":%d}`, len(raw))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	stdout, stderr, err := captureOutput(t, func() error {
		return runSend(context.Background(), []string{"-live", "-server", server.URL, "-json", "-confirm", "auto", payload})
	})
	if err != nil {
		t.Fatalf("send -live: %v", err)
	}
	out := oneJSONObject(t, stdout)
	if out["code"] != "305817" || out["verify_code"] != "482" {
		t.Errorf("stdout = %s, want the code and the verify number of the chosen device", stdout)
	}
	if transferred, ok := out["bytes_transferred"].(float64); !ok || transferred == 0 {
		t.Errorf("stdout = %s, want a positive bytes_transferred", stdout)
	}
	if !strings.Contains(stderr, "305817") {
		t.Errorf("stderr = %q, want the code a script needs before the transfer ends", stderr)
	}
}

// The receiver side end to end over the inline limit: one object on stdout
// that names the saved file and the condition, and the payload kept on disk.
func TestRunJoinJSONReportsAnOverLimitPayloadAndKeepsIt(t *testing.T) {
	withTimeout(t, 30*time.Second)
	// Sealed, this is well past what a 512-byte inline allowance can carry.
	payload := strings.Repeat("x", 5000)
	// The relay seals to whatever recipient the device published on /join.
	joined := struct {
		sync.Mutex
		recipient string
	}{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config":
			fmt.Fprint(w, `{"payload_inline_max_bytes":512,"max_file_bytes":268435456}`)
		case "/api/pipe/join":
			var request struct {
				Recipient string `json:"recipient"`
			}
			_ = json.NewDecoder(r.Body).Decode(&request)
			joined.Lock()
			joined.recipient = request.Recipient
			joined.Unlock()
			fmt.Fprint(w, `{"connection_id":"c1","verify_code":"482","device":"phone","expires_in":180}`)
		case "/api/pipe/status":
			fmt.Fprint(w, `{"status":"selected"}`)
		case "/api/pipe/receive":
			joined.Lock()
			recipient := joined.recipient
			joined.Unlock()
			if recipient == "" {
				http.Error(w, "no recipient published", http.StatusConflict)
				return
			}
			w.Header().Set("Flick-Kind", "text")
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(sealForTest(t, recipient, payload))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	dir := t.TempDir()

	stdout, stderr, err := captureOutput(t, func() error {
		return runOpen(context.Background(), []string{"-server", server.URL, "-json", "-output-dir", dir, "305-817"})
	})
	if err != nil {
		t.Fatalf("open <code>: %v", err)
	}
	out := oneJSONObject(t, stdout)
	if out["over_inline_limit"] != true || out["kind"] != "text" || out["code"] != "305817" {
		t.Errorf("stdout = %s, want the kind, the code, and over_inline_limit", stdout)
	}
	if _, has := out["text"]; has {
		t.Errorf("stdout = %s, a value reached stdout without -reveal", stdout)
	}
	saved, _ := out["saved"].(string)
	if saved == "" {
		t.Fatalf("stdout = %s, want the saved path", stdout)
	}
	got, err := os.ReadFile(saved)
	if err != nil || string(got) != payload {
		t.Errorf("the saved reply is not the payload (err %v, %d bytes)", err, len(got))
	}
	if !strings.Contains(stderr, "inline text limit") {
		t.Errorf("stderr = %q, want the warning", stderr)
	}
}

// TestHelperProcess is the child half of the broken-pipe test: the real
// command path, with stdout on a pipe nobody reads. It is skipped in a
// normal run.
func TestHelperProcess(t *testing.T) {
	withTimeout(t, 30*time.Second)
	if os.Getenv("FLICK_TEST_REVEAL_CHILD") != "1" {
		t.Skip("only meaningful as the child of the broken-pipe test")
	}
	args := os.Args
	for i, arg := range os.Args {
		if arg == "--" {
			args = args[i+1:]
		}
	}
	if err := run(args); err != nil {
		fmt.Fprintln(os.Stderr, "flick:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

// `flick open -reveal <link> | head` with a payload larger than a pipe buffer:
// Go kills a process on a broken stdout pipe unless it says otherwise, and the
// consumed payload would die with it. The command must fail and rescue it.
func TestOpenRevealRescuesThePayloadWhenTheReaderIsGone(t *testing.T) {
	withTimeout(t, 30*time.Second)
	const marker = "the one copy, far larger than any pipe buffer: "
	payload := marker + strings.Repeat("x", 200<<10)
	identity, err := clientcrypto.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	sealed := sealForTest(t, clientcrypto.RecipientStringOf(identity), payload)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/config" {
			fmt.Fprint(w, `{"payload_inline_max_bytes":1044208,"max_file_bytes":268435456}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/open") {
			w.Header().Set("Flick-Kind", "text")
			_, _ = w.Write(sealed)
			return
		}
		fmt.Fprintf(w, `{"id":"secret1","kind":"text","size_bytes":%d,"expires_at":"2026-01-01T00:00:00Z"}`, len(sealed))
	}))
	defer server.Close()

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	stderrFile, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer stderrFile.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--",
		"open", "-server", server.URL, "-reveal", flickcli.BuildShareLink(server.URL, "secret1", identity))
	cmd.Stdout = writer
	cmd.Stderr = stderrFile
	cmd.Env = append(os.Environ(), "FLICK_TEST_REVEAL_CHILD=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	// The child now owns the only write end, and nothing will ever read it.
	reader.Close()
	if err := cmd.Wait(); err == nil {
		t.Fatal("the command reported success although nobody could read the payload")
	}
	if code := cmd.ProcessState.ExitCode(); code != 1 {
		t.Fatalf("the command ended with code %d (killed by a signal: %v) instead of rescuing the payload",
			code, cmd.ProcessState)
	}

	stderr := readFile(t, stderrFile.Name())
	if strings.Contains(stderr, marker) {
		t.Errorf("the payload reached stderr: %q", stderr)
	}
	path := rescuedPath(t, stderr)
	defer os.Remove(path)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat rescue file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("rescue file mode = %v, want 0600", info.Mode().Perm())
	}
	if got, _ := os.ReadFile(path); string(got) != payload {
		t.Errorf("rescue file holds %d bytes, want the whole %d-byte payload", len(got), len(payload))
	}
}

// A -reveal write that fails must not take the consumed payload with it.
func TestFinishOpenedRescuesAPayloadWhoseStdoutWriteFails(t *testing.T) {
	withTimeout(t, 30*time.Second)
	withClosedStdout(t, func() {
		for name, x := range map[string]struct {
			result   flickcli.OpenResult
			reveal   bool
			asJSON   bool
			expected string
		}{
			"plain text": {
				result:   flickcli.OpenResult{Kind: "text", Plaintext: []byte("the one copy")},
				reveal:   true,
				expected: "the one copy",
			},
			"credential": {
				result: flickcli.OpenResult{Kind: "text", Credential: &flickcli.Credential{Type: "login", Fields: []flickcli.CredentialField{
					{ID: "password", Label: "Password", Value: "hunter2", Secret: true},
				}}, Plaintext: []byte(`FLCR1:{"v":1}`)},
				reveal:   true,
				expected: `FLCR1:{"v":1}`,
			},
			"json with values": {
				result:   flickcli.OpenResult{Kind: "text", Plaintext: []byte("the one copy")},
				reveal:   true,
				asJSON:   true,
				expected: "the one copy",
			},
		} {
			t.Run(name, func(t *testing.T) {
				stderr, err := captureStderr(t, func() error {
					return finishOpened(x.result, x.reveal, x.asJSON, nil)
				})
				if !errors.Is(err, flickcli.ErrWriteAfterConsume) {
					t.Fatalf("err = %v, want it to carry ErrWriteAfterConsume", err)
				}
				path := rescuedPath(t, stderr)
				defer os.Remove(path)
				info, err := os.Stat(path)
				if err != nil {
					t.Fatalf("stat rescue file: %v", err)
				}
				if info.Mode().Perm() != 0o600 {
					t.Errorf("rescue file mode = %v, want 0600", info.Mode().Perm())
				}
				if got, _ := os.ReadFile(path); string(got) != x.expected {
					t.Errorf("rescue file = %q, want the payload", got)
				}
			})
		}
	})
}

// A -json write that fails has nothing to rescue: the object held no value, or
// the payload is on disk. The error is plain and names that file.
func TestFinishOpenedDoesNotRescueWhenNoValueWasOnStdout(t *testing.T) {
	withTimeout(t, 30*time.Second)
	for name, x := range map[string]struct {
		result flickcli.OpenResult
		reveal bool
		saved  string
	}{
		"json without -reveal": {
			result: flickcli.OpenResult{Kind: "text", WrittenPath: "saved.txt"},
			saved:  "saved.txt",
		},
		"json without -reveal, nothing saved": {
			result: flickcli.OpenResult{Kind: "text"},
		},
		"json with -reveal, a saved text payload": {
			result: flickcli.OpenResult{Kind: "text", WrittenPath: "saved.txt", Plaintext: []byte("the one copy")},
			reveal: true,
			saved:  "saved.txt",
		},
		"json with -reveal, a file payload": {
			result: flickcli.OpenResult{Kind: "file", WrittenPath: "saved.bin"},
			reveal: true,
			saved:  "saved.bin",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var captured string
			var writeErr error
			withClosedStdout(t, func() {
				captured, writeErr = captureStderr(t, func() error {
					return finishOpened(x.result, x.reveal, true, nil)
				})
			})
			if writeErr == nil || errors.Is(writeErr, flickcli.ErrWriteAfterConsume) {
				t.Fatalf("err = %v, want a plain write error", writeErr)
			}
			if strings.Contains(captured, "Payload written to") {
				t.Errorf("a payload that was not lost was reported as rescued: %q", captured)
			}
			if x.saved != "" && !strings.Contains(writeErr.Error(), x.saved) {
				t.Errorf("err = %v, want it to name the saved file %s", writeErr, x.saved)
			}
		})
	}
}

// The request open and the live receive consume their payload, so both commands
// must rescue a -reveal reply that stdout could not carry.
func TestOpenReplyCommandsRescueARevealedPayloadWhenStdoutIsGone(t *testing.T) {
	withTimeout(t, 30*time.Second)
	const payload = "the only copy of the reply"
	for _, command := range []string{"receive", "open-code"} {
		t.Run(command, func(t *testing.T) {
			var stderr string
			var err error
			withClosedStdout(t, func() {
				stderr, err = captureStderr(t, func() error {
					return openReply(t, command, "text", []byte(payload), "-reveal", "-output-dir", t.TempDir())
				})
			})
			if !errors.Is(err, flickcli.ErrWriteAfterConsume) {
				t.Fatalf("%s: %v, want ErrWriteAfterConsume", command, err)
			}
			if strings.Contains(stderr, payload) {
				t.Errorf("the reply reached stderr: %q", stderr)
			}
			path := rescuedPath(t, stderr)
			defer os.Remove(path)
			if got, _ := os.ReadFile(path); string(got) != payload {
				t.Errorf("rescue file = %q, want the reply", got)
			}
		})
	}
}

// A file reply is saved even under -reveal, and the report names that file: on
// stdout when it can, otherwise in the error.
func TestOpenReplyCommandsSaveAFileUnderReveal(t *testing.T) {
	withTimeout(t, 30*time.Second)
	const payload = "file reply bytes"
	for _, command := range []string{"receive", "open-code"} {
		// A fresh directory per run, so the file it holds is this run's.
		intoFreshDir := func(t *testing.T) (dir string, flags []string) {
			dir = t.TempDir()
			return dir, []string{"-reveal", "-json", "-output-dir", dir}
		}

		t.Run(command, func(t *testing.T) {
			_, flags := intoFreshDir(t)
			stdout, _, err := captureOutput(t, func() error {
				return openReply(t, command, "file", []byte(payload), flags...)
			})
			if err != nil {
				t.Fatalf("%s: %v", command, err)
			}
			out := oneJSONObject(t, stdout)
			if out["kind"] != "file" || out["filename"] != "photo.jpg" {
				t.Errorf("stdout = %s, want the saved file and its decrypted name", stdout)
			}
			if _, has := out["text"]; has {
				t.Errorf("stdout = %s, file bytes were put on stdout", stdout)
			}
			saved, _ := out["saved"].(string)
			if got, err := os.ReadFile(saved); err != nil || string(got) != payload {
				t.Errorf("the saved reply is not the payload (err %v, path %q)", err, saved)
			}
		})

		t.Run(command+" with stdout gone", func(t *testing.T) {
			dir, flags := intoFreshDir(t)
			var stderr string
			var err error
			withClosedStdout(t, func() {
				stderr, err = captureStderr(t, func() error {
					return openReply(t, command, "file", []byte(payload), flags...)
				})
			})
			if err == nil || errors.Is(err, flickcli.ErrWriteAfterConsume) {
				t.Fatalf("%s: %v, want a plain write error", command, err)
			}
			if strings.Contains(stderr, "Payload written to") {
				t.Errorf("a saved file was reported as rescued: %q", stderr)
			}
			saved := filepath.Join(dir, onlyEntryIn(t, dir))
			if got, readErr := os.ReadFile(saved); readErr != nil || string(got) != payload {
				t.Errorf("the saved reply is not the payload (err %v, path %q)", readErr, saved)
			}
			if !strings.Contains(err.Error(), saved) {
				t.Errorf("err = %v, want it to name %s", err, saved)
			}
		})
	}
}

// SIGPIPE is ignored, so a stdout that cannot take the result must fail the
// command instead of letting it exit 0 without having delivered anything.
func TestRunFailsWhenStdoutCannotCarryItsResult(t *testing.T) {
	withTimeout(t, 30*time.Second)
	const config = `{"payload_inline_max_bytes":1044208,"max_file_bytes":268435456}`
	newServer := func(handler http.HandlerFunc) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/config" {
				fmt.Fprint(w, config)
				return
			}
			handler(w, r)
		}))
	}

	t.Run("send", func(t *testing.T) {
		server := newServer(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"id":"secret1","expires_at":"2026-01-01T00:00:00Z"}`)
		})
		defer server.Close()

		err := runWithClosedStdout(t, "send", "-server", server.URL, "payload")
		want := "the secret was created and expires at 2026-01-01T00:00:00Z, but its link could not be written to stdout"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
	})

	t.Run("open", func(t *testing.T) {
		const payload = "saved, but never announced"
		identity, err := clientcrypto.NewIdentity()
		if err != nil {
			t.Fatal(err)
		}
		sealed := mustSeal(clientcrypto.RecipientStringOf(identity), payload)
		server := newServer(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/open") {
				w.Header().Set("Flick-Kind", "text")
				_, _ = w.Write(sealed)
				return
			}
			fmt.Fprintf(w, `{"id":"secret1","kind":"text","size_bytes":%d,"expires_at":"2026-01-01T00:00:00Z"}`, len(sealed))
		})
		defer server.Close()
		dir := t.TempDir()

		err = runWithClosedStdout(t, "open", "-server", server.URL, "-output-dir", dir,
			flickcli.BuildShareLink(server.URL, "secret1", identity))
		if err == nil || errors.Is(err, flickcli.ErrWriteAfterConsume) {
			t.Fatalf("err = %v, want a plain write error that leaves the saved file alone", err)
		}
		saved := filepath.Join(dir, onlyEntryIn(t, dir))
		if got, _ := os.ReadFile(saved); string(got) != payload {
			t.Errorf("the saved file = %q, want the payload", got)
		}
		if !strings.Contains(err.Error(), saved) {
			t.Errorf("err = %v, want it to name %s", err, saved)
		}
	})

	t.Run("request", func(t *testing.T) {
		server := newServer(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"id":"req1","expires_at":"2026-01-01T00:00:00Z","submission_token":"s","retrieval_token":"r"}`)
		})
		defer server.Close()

		err := runWithClosedStdout(t, "request", "-server", server.URL)
		want := "the request was created and expires at 2026-01-01T00:00:00Z," +
			" but its submission link could not be written to stdout"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
	})

	t.Run("live", func(t *testing.T) {
		var mu sync.Mutex
		cancelled := 0
		server := newServer(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch r.URL.Path {
			case "/api/pipe/init":
				fmt.Fprint(w, `{"code":"305817","expires_in":180,"sender_token":"sender-token"}`)
			case "/api/pipe/cancel":
				if r.Header.Get("X-Flick-Pipe-Sender") != "sender-token" {
					http.NotFound(w, r)
					return
				}
				cancelled++
			default:
				http.NotFound(w, r)
			}
		})
		defer server.Close()

		err := runWithClosedStdout(t, "send", "-live", "-server", server.URL, "-confirm", "auto", "payload")
		want := "the live code could not be written to stdout, so nothing was sent"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
		mu.Lock()
		defer mu.Unlock()
		if cancelled != 1 {
			t.Errorf("the room was cancelled %d time(s), want it released once nobody can learn the code", cancelled)
		}
	})
}

// openReply runs the receiving half of a request link or of a live transfer
// against a fake that replies with payload as kind.
func openReply(t *testing.T, command, kind string, payload []byte, flags ...string) error {
	t.Helper()
	reply := func(recipient string) (string, string, []byte) {
		body := mustSeal(recipient, string(payload))
		if kind != "file" {
			return kind, "", body
		}
		// The name travels beside the body, sealed to the same recipient.
		return kind, base64.StdEncoding.EncodeToString(mustSeal(recipient, "photo.jpg")), body
	}
	if command == "open-code" {
		server := relayWithReply(reply)
		defer server.Close()
		return runOpen(context.Background(), append(append([]string{"-server", server.URL}, flags...), "305817"))
	}

	identity, err := clientcrypto.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	recipient := clientcrypto.RecipientStringOf(identity)
	kindOf, encryptedFilename, body := reply(recipient)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config":
			fmt.Fprint(w, `{"payload_inline_max_bytes":1044208,"max_file_bytes":268435456}`)
		case "/api/requests/req1/owner":
			fmt.Fprintf(w, `{"fingerprint":%q,"expires_at":"2026-01-01T00:00:00Z","state":"submitted"}`,
				clientcrypto.RecipientFingerprint(recipient))
		case "/api/requests/req1/open":
			w.Header().Set("Flick-Kind", kindOf)
			if encryptedFilename != "" {
				w.Header().Set("Flick-Encrypted-Filename", encryptedFilename)
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	return runReceive(context.Background(), append(append([]string{"-server", server.URL}, flags...),
		flickcli.BuildRetrievalLink(server.URL, "req1", token, identity)))
}

// relayWithReply is a relay that selects the first device to join and hands it
// the reply sealed to whatever recipient that device published.
func relayWithReply(reply func(recipient string) (kind, encryptedFilename string, body []byte)) *httptest.Server {
	var mu sync.Mutex
	var joined string
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config":
			fmt.Fprint(w, `{"payload_inline_max_bytes":1044208,"max_file_bytes":268435456}`)
		case "/api/pipe/join":
			var request struct {
				Recipient string `json:"recipient"`
			}
			_ = json.NewDecoder(r.Body).Decode(&request)
			mu.Lock()
			joined = request.Recipient
			mu.Unlock()
			fmt.Fprint(w, `{"connection_id":"c1","verify_code":"482","device":"phone","expires_in":180}`)
		case "/api/pipe/status":
			fmt.Fprint(w, `{"status":"selected"}`)
		case "/api/pipe/receive":
			mu.Lock()
			recipient := joined
			mu.Unlock()
			if recipient == "" {
				http.Error(w, "no recipient published", http.StatusConflict)
				return
			}
			kind, encryptedFilename, body := reply(recipient)
			w.Header().Set("Flick-Kind", kind)
			if encryptedFilename != "" {
				w.Header().Set("Flick-Encrypted-Filename", encryptedFilename)
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
}

// withClosedStdout makes every stdout write fail, as it does once the reader of a pipe is gone.
func withClosedStdout(t *testing.T, body func()) {
	t.Helper()
	closed, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = closed
	t.Cleanup(func() { os.Stdout = original })
	body()
}

// runWithClosedStdout is the real command entry with a stdout that takes nothing.
func runWithClosedStdout(t *testing.T, args ...string) error {
	t.Helper()
	var err error
	withClosedStdout(t, func() {
		_, err = captureStderr(t, func() error { return run(args) })
	})
	return err
}

// onlyEntryIn is the single name dir holds.
func onlyEntryIn(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("%s holds %d entries (err %v), want exactly one file", dir, len(entries), err)
	}
	return entries[0].Name()
}

func TestRunLiveRefusesWithoutATerminalOrConfirm(t *testing.T) {
	withTimeout(t, 30*time.Second)
	withStdin(t, "payload\n", func() {
		err := runSend(context.Background(), []string{"-live", "payload"})
		if err == nil || !strings.Contains(err.Error(), "-confirm") {
			t.Errorf("err = %v, want the -confirm refusal before any room is created", err)
		}
	})
}

func TestReadInputReadsStdinForADash(t *testing.T) {
	withTimeout(t, 30*time.Second)
	withStdin(t, `{"v":1}`, func() {
		data, err := readInput("-")
		if err != nil {
			t.Fatalf("readInput -: %v", err)
		}
		if string(data) != `{"v":1}` {
			t.Errorf("readInput - = %q", data)
		}
	})

	path := filepath.Join(t.TempDir(), "cred.json")
	if err := os.WriteFile(path, []byte("from-file"), 0o600); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	data, err := readInput(path)
	if err != nil {
		t.Fatalf("readInput path: %v", err)
	}
	if string(data) != "from-file" {
		t.Errorf("readInput path = %q", data)
	}
}

func TestPrintOpenJSONHidesValuesUnlessRevealed(t *testing.T) {
	withTimeout(t, 30*time.Second)
	cred := flickcli.Credential{
		Type:  "login",
		Title: "prod",
		Fields: []flickcli.CredentialField{
			{ID: "username", Label: "Username", Value: "alice", Secret: false},
			{ID: "password", Label: "Password", Value: "hunter2", Secret: true},
		},
	}

	defaultJSON, _, err := captureOutput(t, func() error {
		return reportOpenedResult(flickcli.OpenResult{Kind: "text", Credential: &cred, WrittenPath: "out.txt"}, false, true, nil)
	})
	if err != nil {
		t.Fatalf("print: %v", err)
	}
	if strings.Contains(defaultJSON, "hunter2") {
		t.Errorf("default -json leaked a secret value: %s", defaultJSON)
	}
	if !strings.Contains(defaultJSON, `"saved":"out.txt"`) || !strings.Contains(defaultJSON, `"kind":"credential"`) {
		t.Errorf("default -json = %s, want the saved path and kind", defaultJSON)
	}
	if !strings.Contains(defaultJSON, `"value":"alice"`) {
		t.Errorf("default -json hid a non-secret value: %s", defaultJSON)
	}

	revealedJSON, _, err := captureOutput(t, func() error {
		return reportOpenedResult(flickcli.OpenResult{Kind: "text", Credential: &cred}, true, true, nil)
	})
	if err != nil {
		t.Fatalf("print: %v", err)
	}
	if !strings.Contains(revealedJSON, "hunter2") {
		t.Errorf("revealed -json lost the secret value: %s", revealedJSON)
	}

	textJSON, _, err := captureOutput(t, func() error {
		return reportOpenedResult(flickcli.OpenResult{Kind: "text", Plaintext: []byte("the payload")}, true, true, nil)
	})
	if err != nil {
		t.Fatalf("print: %v", err)
	}
	if !strings.Contains(textJSON, `"text":"the payload"`) {
		t.Errorf("revealed text -json = %s", textJSON)
	}
}

func TestPromptTTLTakesTheDefaultOnAnEmptyLine(t *testing.T) {
	withTimeout(t, 30*time.Second)
	withStdin(t, "\n", func() {
		_, _, err := captureOutput(t, func() error {
			chosen, err := promptTTL(time.Hour)
			if chosen != time.Hour {
				t.Errorf("ttl = %s, want the 1h default", chosen)
			}
			return err
		})
		if err != nil {
			t.Fatalf("promptTTL: %v", err)
		}
	})
}

func TestPromptTTLReadsADurationAndRejectsGarbage(t *testing.T) {
	withTimeout(t, 30*time.Second)
	withStdin(t, "24h\n", func() {
		_, _, err := captureOutput(t, func() error {
			chosen, err := promptTTL(time.Hour)
			if chosen != 24*time.Hour {
				t.Errorf("ttl = %s, want 24h", chosen)
			}
			return err
		})
		if err != nil {
			t.Fatalf("promptTTL: %v", err)
		}
	})

	withStdin(t, "tomorrow\n", func() {
		_, _, err := captureOutput(t, func() error {
			_, err := promptTTL(time.Hour)
			return err
		})
		if err == nil {
			t.Error("promptTTL accepted a value that is not a duration")
		}
	})
}

func TestPromptTTLAsksAgainInsteadOfGivingUp(t *testing.T) {
	withTimeout(t, 30*time.Second)
	withStdin(t, "tomorrow\n999h\n24h\n", func() {
		_, stderr, err := captureOutput(t, func() error {
			chosen, err := promptTTL(time.Hour)
			if chosen != 24*time.Hour {
				t.Errorf("ttl = %s, want 24h", chosen)
			}
			return err
		})
		if err != nil {
			t.Fatalf("promptTTL: %v", err)
		}
		if !strings.Contains(stderr, "not a duration") {
			t.Errorf("stderr did not explain the bad duration: %q", stderr)
		}
		if !strings.Contains(stderr, "A secret lives between") {
			t.Errorf("stderr did not reject an out-of-range lifetime: %q", stderr)
		}
	})
}

func TestPromptsTreatEndOfInputAsACancel(t *testing.T) {
	withTimeout(t, 30*time.Second)
	withStdin(t, "", func() {
		_, _, err := captureOutput(t, func() error {
			_, err := promptTTL(time.Hour)
			return err
		})
		if !errors.Is(err, errCancelled) {
			t.Errorf("promptTTL at EOF = %v, want a cancel", err)
		}
	})
	withStdin(t, "", func() {
		_, _, err := captureOutput(t, func() error {
			answered, err := promptYesNo("Protect it? [y/N]: ")
			if answered {
				t.Error("EOF was read as yes")
			}
			return err
		})
		if !errors.Is(err, errCancelled) {
			t.Errorf("promptYesNo at EOF = %v, want a cancel", err)
		}
	})
}

func TestPromptYesNoOnlyAcceptsYes(t *testing.T) {
	withTimeout(t, 30*time.Second)
	for typed, want := range map[string]bool{
		"y\n": true, "Y\n": true, "yes\n": true,
		"\n": false, "n\n": false, "sure\n": false,
	} {
		withStdin(t, typed, func() {
			_, _, err := captureOutput(t, func() error {
				answered, err := promptYesNo("Protect it? [y/N]: ")
				if answered != want {
					t.Errorf("promptYesNo(%q) = %v, want %v", typed, answered, want)
				}
				return err
			})
			if err != nil {
				t.Fatalf("promptYesNo: %v", err)
			}
		})
	}
}

func TestReadLineLeavesTheRestOfStdinForTheNextReader(t *testing.T) {
	withTimeout(t, 30*time.Second)
	withStdin(t, "24h\nthe next answer\n", func() {
		first, err := readLine()
		if err != nil {
			t.Fatalf("readLine: %v", err)
		}
		second, err := readLine()
		if err != nil {
			t.Fatalf("readLine: %v", err)
		}
		if first != "24h" || second != "the next answer" {
			t.Errorf("lines = %q and %q", first, second)
		}
	})
}

func TestFlagGivenDistinguishesATypedFlagFromItsDefault(t *testing.T) {
	withTimeout(t, 30*time.Second)
	flags := newSendFlags()
	if err := flags.Parse([]string{"-ttl", "1h"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !flagGiven(flags, "ttl") {
		t.Error("a typed -ttl was reported as absent")
	}
	if flagGiven(flags, "passphrase") {
		t.Error("an untouched -passphrase was reported as given")
	}
}

func TestRescueWritesATextSecretToAFileInsteadOfStdout(t *testing.T) {
	withTimeout(t, 30*time.Second)
	cause := errors.New("disk full")

	stdout, stderr, err := captureOutput(t, func() error {
		return rescue(flickcli.OpenResult{Kind: "text", Plaintext: []byte("sk-live-value")}, cause)
	})

	if !errors.Is(err, cause) {
		t.Errorf("err = %v, want it to carry the cause", err)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want no payload bytes there", stdout)
	}
	if !strings.Contains(stderr, "only remaining copy") {
		t.Errorf("stderr did not warn that this is the last copy: %q", stderr)
	}
	path := rescuedPath(t, stderr)
	defer os.Remove(path)
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read rescue file: %v", err)
	}
	if string(saved) != "sk-live-value" {
		t.Errorf("rescue file = %q, want the payload", saved)
	}
}

func TestRescueNamesTheRescuedFile(t *testing.T) {
	withTimeout(t, 30*time.Second)
	rescued := filepath.Join(t.TempDir(), ".flick-partial-1")
	if err := os.WriteFile(rescued, []byte("binary payload"), 0o600); err != nil {
		t.Fatalf("seed rescued file: %v", err)
	}

	stdout, stderr, err := captureOutput(t, func() error {
		return rescue(flickcli.OpenResult{Kind: "file", RescuedPath: rescued}, errors.New("no unused filename"))
	})

	if err == nil {
		t.Fatal("rescue reported success for a secret that could not be written")
	}
	if stdout != "" {
		t.Errorf("file bytes were dumped on stdout: %q", stdout)
	}
	if got := rescuedPath(t, stderr); got != rescued {
		t.Errorf("announced %q, want %q", got, rescued)
	}
	if !strings.Contains(stderr, "only remaining copy") {
		t.Errorf("stderr did not warn that this is the last copy: %q", stderr)
	}
}

func TestRescueReportsALostFile(t *testing.T) {
	withTimeout(t, 30*time.Second)
	stdout, stderr, err := captureOutput(t, func() error {
		return rescue(flickcli.OpenResult{Kind: "file"}, errors.New("disk full"))
	})

	if err == nil {
		t.Fatal("rescue reported success for a secret that could not be written")
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	if strings.Contains(stderr, "Payload written to") || !strings.Contains(stderr, "could not be saved") {
		t.Errorf("stderr = %q, want it to report the file as lost", stderr)
	}
}

func rescuedPath(t *testing.T, stderr string) string {
	t.Helper()
	_, after, found := strings.Cut(stderr, "Payload written to ")
	if !found {
		t.Fatalf("stderr never named the rescue file: %q", stderr)
	}
	path, _, found := strings.Cut(after, " —")
	if !found {
		t.Fatalf("stderr did not terminate the rescue path: %q", stderr)
	}
	return path
}

// captureStderr swaps only stderr, so a test can supply its own stdout.
func captureStderr(t *testing.T, body func() error) (captured string, err error) {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatalf("create capture file: %v", err)
	}
	defer file.Close()
	original := os.Stderr
	os.Stderr = file
	err = body()
	os.Stderr = original
	return readFile(t, file.Name()), err
}

func captureOutput(t *testing.T, body func() error) (stdout, stderr string, err error) {
	t.Helper()
	dir := t.TempDir()
	outFile, stdoutErr := os.Create(filepath.Join(dir, "stdout"))
	errFile, stderrErr := os.Create(filepath.Join(dir, "stderr"))
	if stdoutErr != nil || stderrErr != nil {
		t.Fatalf("create capture files: %v %v", stdoutErr, stderrErr)
	}
	defer outFile.Close()
	defer errFile.Close()

	originalOut, originalErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outFile, errFile
	err = body()
	os.Stdout, os.Stderr = originalOut, originalErr

	return readFile(t, outFile.Name()), readFile(t, errFile.Name()), err
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(content)
}

func withStdin(t *testing.T, content string, body func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("seed stdin: %v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open stdin: %v", err)
	}
	defer file.Close()

	original := os.Stdin
	os.Stdin = file
	t.Cleanup(func() { os.Stdin = original })
	body()
}
