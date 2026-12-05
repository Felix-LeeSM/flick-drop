// The passphrase, the secret's identity, and the plaintext never leave this process.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/Felix-LeeSM/flick-drop/internal/clientcrypto"
	"github.com/Felix-LeeSM/flick-drop/internal/flickcli"
)

// Stamped with -ldflags "-X main.version=..."; empty for `go install`, which falls back to the module version.
var version string

// Matches DEFAULT_API_BASE_URL in web/src/lib/api/secrets.ts.
const defaultAPIURL = "http://localhost:8080"

const serverUsage = "Flick server URL; a bare host gets https:// (default: $FLICK_SERVER, else " + defaultAPIURL + ")"

const usage = `flick — one-time encrypted secret links

Usage:
  flick send [flags] [text]           Create a secret and print its share link
  flick send -live [flags] [text]     Stream a secret to a nearby device by code
  flick open [flags] <link|id|code>   Open a secret or a live transfer once
  flick request [flags]               Create a one-time request link pair
  flick submit [flags] <link> [text]  Send a secret into a request link
  flick receive [flags] <link|->      Retrieve the reply to a request link
  flick version                       Print the client version

Run "flick <command> -h" for the flags of a command.

Flags may go before or after the text or the link, in any order:
  flick send -ttl 24h "db password"
  flick send "db password" -ttl 24h

Point every command at your server once, or per command with -server:
  export FLICK_SERVER=flick.example
A bare host means https://. Plain http:// works only for localhost, the same
hosts where the web app runs.

-generate-passphrase protects the secret with a generated 80-bit passphrase
and prints it on stderr, apart from the link on stdout:
  flick send -generate-passphrase "db password"

Run "flick send" with nothing to send and it asks for the secret, its lifetime,
and whether to protect it with a passphrase, one at a time.

-file - reads the file from stdin, and -name sets the name the recipient sees:
  tar czf - ./config | flick send -file - -name config.tgz

A structured credential (what the web's login, card, identity, and custom
forms produce) is sent as JSON carrying "v":1, a "type", and "fields":
  flick send -credential login.json

A request link asks someone to send you a secret once: "flick request" prints
a submission link to share and a private retrieval link to keep — the retrieval
link holds the only key, so pipe it instead of leaving it in shell history:
  flick receive - < retrieval-link.txt

A live transfer streams a secret to a nearby device without storing it; the
receiver opens the printed code in a browser or a terminal and confirms
themselves with a 3-digit number read out loud:
  flick send -live "wifi password"
  flick open 305817
  flick open 'https://flick.example/#code=305817'
Without a terminal, say how to confirm the receiver ("-confirm auto" takes the
first device, "-confirm 482" waits for that number).

An opened secret is saved to a 0600 file and only its path is printed, so
decrypted values never land in terminal scrollback or piped command logs.
Pass -reveal to print the payload itself instead: text byte-exact, a
credential as label-colon-value lines. To pipe text into a file, say
  flick open -reveal <link> > secret.txt

Piped text is sent byte-exact, trailing newlines included. echo adds one;
printf '%s' does not:
  printf '%s' "$TOKEN" | flick send

Text that begins with a dash needs "--" first, or it is read as a flag:
  flick send -- -----BEGIN...

Environment:
  FLICK_SERVER        Default server URL (overridden by -server)
  FLICK_URL           Older name of FLICK_SERVER, read when FLICK_SERVER is unset
  FLICK_PASSPHRASE    Passphrase for non-interactive use, instead of a prompt
                      (with stdin piped, the prompt reads from the terminal)

Older names that still work: "flick live" is "flick send -live", "flick join"
is "flick open <code>", and -url is -server.
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "flick:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		io.WriteString(os.Stderr, usage)
		return errors.New("no command given")
	}

	// A write to a pipe whose reader is gone must fail with an error, not kill the
	// process: under -reveal the payload exists only here and still needs its rescue.
	signal.Ignore(syscall.SIGPIPE)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch args[0] {
	case "send":
		return runSend(ctx, args[1:])
	case "open":
		return runOpen(ctx, args[1:])
	case "request":
		return runRequest(ctx, args[1:])
	case "submit":
		return runSubmit(ctx, args[1:])
	case "receive":
		return runReceive(ctx, args[1:])
	case "live":
		fmt.Fprintln(os.Stderr, `flick: "flick live" is now "flick send -live"`)
		return runSend(ctx, append([]string{"-live"}, args[1:]...))
	case "join":
		fmt.Fprintln(os.Stderr, `flick: "flick join" is now "flick open"`)
		return runJoin(ctx, args[1:])
	case "version":
		return printLine(clientVersion())
	case "-h", "--help", "help":
		io.WriteString(os.Stdout, usage)
		return nil
	default:
		io.WriteString(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runSend(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("flick send", flag.ContinueOnError)
	filePath := flags.String("file", "", `Encrypt and send this file instead of text ("-" reads stdin)`)
	fileName := flags.String("name", "", fileNameUsage)
	credentialPath := flags.String("credential", "",
		`Send this credential JSON file instead of text (FLCR1 prefix optional; "-" reads stdin)`)
	askPassphrase := flags.Bool("passphrase", false,
		"Protect the secret with a passphrase the recipient must type (otherwise the key travels in the link)")
	generatePassphrase := flags.Bool("generate-passphrase", false,
		`Protect the secret with a generated 80-bit passphrase, printed on stderr (in the -json object as "passphrase")`)
	ttl := flags.Duration("ttl", flickcli.DefaultTTL,
		fmt.Sprintf("Lifetime before the secret expires (%s to %s)", flickcli.MinTTL, flickcli.MaxTTL))
	serverFlag := addServerFlag(flags, serverUsage)
	shareURL := flags.String("share-url", "",
		"Origin to render the share link with, when it differs from -server (a split dev stack)")
	live := flags.Bool("live", false,
		"Stream the secret to a nearby device by a 6-digit code instead of creating a link; nothing is stored")
	confirm := flags.String("confirm", "",
		`With -live, how to confirm the receiver: "auto" sends to the first waiting device, a 3-digit number waits for it; the default asks on a terminal`)
	asJSON := flags.Bool("json", false,
		"Print the result as JSON; with -live the 6-digit code is written to stderr as soon as the room exists")
	if err := flags.Parse(hoistFlags(flags, args)); err != nil {
		return err
	}
	if *fileName != "" && *filePath == "" {
		return errNameWithoutFile
	}
	server, err := serverFlag.orDefault()
	if err != nil {
		return err
	}

	if *live {
		// A live transfer is never stored, so nothing a stored link needs applies to it.
		for _, name := range []string{"ttl", "passphrase", "generate-passphrase", "share-url"} {
			if flagGiven(flags, name) {
				return fmt.Errorf("-%s applies to a stored link, not to -live: a live transfer is never stored", name)
			}
		}
		return sendLive(ctx, newClient(server), liveSendInput{
			filePath:       *filePath,
			fileName:       *fileName,
			credentialPath: *credentialPath,
			confirm:        *confirm,
			args:           flags.Args(),
			asJSON:         *asJSON,
		})
	}
	if flagGiven(flags, "confirm") {
		return errors.New("-confirm applies only to -live")
	}
	if _, fromEnv := os.LookupEnv("FLICK_PASSPHRASE"); *generatePassphrase && fromEnv {
		return errors.New("-generate-passphrase and FLICK_PASSPHRASE both set the passphrase; use one")
	}

	if err := checkShareURL(*shareURL); err != nil {
		return err
	}
	opts := flickcli.SendOptions{TTL: *ttl, ShareOrigin: *shareURL}
	wantPassphrase := *askPassphrase || *generatePassphrase
	newPassphrase := readNewPassphrase
	if *generatePassphrase {
		newPassphrase = clientcrypto.GeneratePassphrase
	}

	client := newClient(server)

	switch {
	case *filePath != "":
		if flags.NArg() > 0 {
			return errors.New("send a file or text, not both")
		}
		if *credentialPath != "" {
			return errors.New("send a file or a credential, not both")
		}
		file, name, err := openFileInput(*filePath, *fileName)
		if err != nil {
			return err
		}
		defer file.Close()
		opts.File = file
		opts.FileName = name
	case *credentialPath != "":
		if flags.NArg() > 0 {
			return errors.New("send a credential or text, not both")
		}
		data, err := readInput(*credentialPath)
		if err != nil {
			return err
		}
		opts.Credential = string(data)
	case flags.NArg() == 0 && term.IsTerminal(int(os.Stdin.Fd())):
		text, err := promptSecretText()
		if err != nil {
			return err
		}
		opts.Text = text
		if !flagGiven(flags, "ttl") {
			if opts.TTL, err = promptTTL(*ttl); err != nil {
				return err
			}
		}
		if !wantPassphrase {
			if wantPassphrase, err = promptYesNo("Protect it with a passphrase? [y/N]: "); err != nil {
				return err
			}
		}
	default:
		if wantPassphrase {
			// Before Config, so a missing terminal fails before any request.
			if opts.Passphrase, err = newPassphrase(); err != nil {
				return err
			}
		}
		// Fetched only here so a refused -file - or credential input makes no request.
		limits := client.Config(ctx)
		text, err := readText(flags.Args(), limits.PayloadInlineMaxBytes)
		if err != nil {
			return err
		}
		opts.Text = text
	}

	if wantPassphrase && opts.Passphrase == "" {
		passphrase, err := newPassphrase()
		if err != nil {
			return err
		}
		opts.Passphrase = passphrase
	}

	result, err := flickcli.Send(ctx, client, opts)
	if err != nil {
		return err
	}

	if *asJSON {
		object := map[string]any{
			"id":         result.ID,
			"link":       result.Link,
			"expires_at": result.ExpiresAt,
			"model":      result.Model,
		}
		if *generatePassphrase {
			object["passphrase"] = opts.Passphrase
		}
		return json.NewEncoder(os.Stdout).Encode(object)
	}
	if err := printLine(result.Link); err != nil {
		return fmt.Errorf("the secret was created and expires at %s, but its link could not be written to stdout: %w",
			result.ExpiresAt, err)
	}
	if t, err := time.Parse(time.RFC3339, result.ExpiresAt); err == nil {
		fmt.Fprintf(os.Stderr, "Expires %s. Opens once, then it is gone.\n", t.Format(time.RFC3339))
	} else {
		fmt.Fprintf(os.Stderr, "Expires %s. Opens once, then it is gone.\n", result.ExpiresAt)
	}
	if *generatePassphrase {
		// stderr, so the link on stdout and the passphrase never travel down the same pipe.
		fmt.Fprintf(os.Stderr, "Passphrase: %s\n", opts.Passphrase)
	}
	if result.Model == "passphrase" {
		fmt.Fprintln(os.Stderr, "The recipient needs the passphrase. Send it through a different channel than the link.")
	}
	return nil
}

func runOpen(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("flick open", flag.ContinueOnError)
	opened := addOpenFlags(flags)
	if err := flags.Parse(hoistFlags(flags, args)); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("give exactly one share link, secret ID, or 6-digit live transfer code")
	}
	if err := opened.checkDestination(); err != nil {
		return err
	}
	server, err := opened.server.given()
	if err != nil {
		return err
	}

	// A secret ID is 128 bits of base62 or base64url, never six digits, so a code is unambiguous.
	live, isLive, err := flickcli.ParseLiveLink(flags.Arg(0))
	if err != nil {
		return err
	}
	if isLive {
		return joinLive(ctx, live, server, opened)
	}

	link, err := flickcli.ParseShareLink(flags.Arg(0))
	if err != nil {
		return err
	}
	if server == "" {
		// A deployed Flick serves /api and /s on one origin (deploy/base/ingress.yaml).
		server = link.Origin
	}
	if server == "" {
		if server, err = defaultServer(); err != nil {
			return err
		}
	}

	result, err := flickcli.Open(ctx, newClient(server), flickcli.OpenOptions{
		Link:       link,
		Passphrase: readExistingPassphrase,
		OutputPath: *opened.output,
		OutputDir:  *opened.outputDir,
		Reveal:     *opened.reveal,
	})
	if errors.Is(err, flickcli.ErrWriteAfterConsume) {
		return rescue(result, err)
	}
	if err != nil {
		return err
	}

	return finishOpened(result, *opened.reveal, *opened.asJSON, nil)
}

// openFlags are the destination and server flags of every command that opens
// a payload: flick open on either path, and the flick join alias.
type openFlags struct {
	output    *string
	outputDir *string
	reveal    *bool
	asJSON    *bool
	server    serverFlag
}

func addOpenFlags(flags *flag.FlagSet) openFlags {
	return openFlags{
		output:    flags.String("output", "", "Write the payload to this exact path"),
		outputDir: flags.String("output-dir", ".", "Directory to save the payload into"),
		reveal: flags.Bool("reveal", false,
			"Print the payload to stdout instead of saving it (text byte-exact; a credential as label: value lines; a file secret is always saved to disk)"),
		asJSON: flags.Bool("json", false, "Print the result as JSON (values only together with -reveal)"),
		server: addServerFlag(flags,
			"Flick server URL; a bare host gets https:// (default: the link's origin, else $FLICK_SERVER, else "+defaultAPIURL+")"),
	}
}

func (o openFlags) checkDestination() error {
	if *o.reveal && *o.output != "" {
		return errors.New("choose one destination: -reveal for stdout or -output for a file")
	}
	return nil
}

// finishOpened reports an opened payload and rescues a value whose stdout write
// failed: once consumed, that value exists only in this process.
func finishOpened(result flickcli.OpenResult, reveal, asJSON bool, extra map[string]any) error {
	err := reportOpenedResult(result, reveal, asJSON, extra)
	if errors.Is(err, flickcli.ErrWriteAfterConsume) {
		return rescue(result, err)
	}
	return err
}

// printLine writes one line to stdout and reports a failed write: run ignores
// SIGPIPE, so a reader that is already gone must not pass for success.
func printLine(text string) error {
	_, err := fmt.Println(text)
	return err
}

// The common human rendering for every opened payload: path on stdout, values
// only under reveal, masked credential summary on stderr.
func reportOpened(result flickcli.OpenResult, reveal bool) error {
	if result.WrittenPath != "" {
		if result.FilenameUnreadable {
			fmt.Fprintln(os.Stderr, "flick: the sender's filename could not be decrypted; saved under a generic name.")
		}
		// The path is the machine-readable outcome; values stay off stdout.
		pathErr := printLine(result.WrittenPath)
		if result.Credential != nil {
			for _, line := range result.Credential.SummaryLines() {
				fmt.Fprintln(os.Stderr, line)
			}
			fmt.Fprintln(os.Stderr, "Secret fields are masked here; the values are in the file. Run with -reveal to print them.")
		}
		if result.Kind == "file" && reveal {
			// stdout cannot be reserved, so a streamed file never goes there, not even under -reveal.
			fmt.Fprintln(os.Stderr, "A file secret is saved, not revealed; the path above is the result.")
		}
		if pathErr != nil {
			return fmt.Errorf("the payload was saved to %s, but its path could not be written to stdout: %w",
				result.WrittenPath, pathErr)
		}
		return nil
	}
	if result.Credential != nil {
		if _, err := fmt.Fprintln(os.Stdout, result.Credential.RevealText()); err != nil {
			return fmt.Errorf("%w: %w", flickcli.ErrWriteAfterConsume, err)
		}
		return nil
	}
	if _, err := os.Stdout.Write(result.Plaintext); err != nil {
		return fmt.Errorf("%w: %w", flickcli.ErrWriteAfterConsume, err)
	}
	if !strings.HasSuffix(string(result.Plaintext), "\n") && term.IsTerminal(int(os.Stdout.Fd())) {
		// Keep piped output byte-exact.
		fmt.Println()
	}
	return nil
}

func runRequest(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("flick request", flag.ContinueOnError)
	ttl := flags.Duration("ttl", flickcli.DefaultTTL,
		fmt.Sprintf("Lifetime before the request expires (%s to %s)", flickcli.MinTTL, flickcli.MaxTTL))
	note := flags.String("note", "", "Note shown to the person opening your request link (at most 1024 bytes)")
	serverFlag := addServerFlag(flags, serverUsage)
	shareURL := flags.String("share-url", "",
		"Origin to render the links with, when it differs from -server (a split dev stack)")
	asJSON := flags.Bool("json", false, "Print the result as JSON")
	if err := flags.Parse(hoistFlags(flags, args)); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return errors.New("flick request takes no arguments, only flags")
	}
	server, err := serverFlag.orDefault()
	if err != nil {
		return err
	}

	if err := checkShareURL(*shareURL); err != nil {
		return err
	}
	result, err := flickcli.CreateRequest(ctx, newClient(server), flickcli.RequestOptions{
		TTL:         *ttl,
		Note:        *note,
		ShareOrigin: *shareURL,
	})
	if err != nil {
		return err
	}

	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"id":              result.ID,
			"expires_at":      result.ExpiresAt,
			"submission_link": result.SubmissionLink,
			"retrieval_link":  result.RetrievalLink,
			"note":            result.HasNote,
		})
	}
	links := []struct{ notice, link, failure string }{
		{"Share this submission link — it works once, until it expires:", result.SubmissionLink,
			"but its submission link could not be written to stdout"},
		{"Keep this private retrieval link. It carries the only key to the reply; losing it loses the reply:", result.RetrievalLink,
			"but its private retrieval link could not be written to stdout, so a reply to it can no longer be read"},
	}
	for _, link := range links {
		fmt.Fprintln(os.Stderr, link.notice)
		if err := printLine(link.link); err != nil {
			return fmt.Errorf("the request was created and expires at %s, %s: %w", result.ExpiresAt, link.failure, err)
		}
	}
	if t, err := time.Parse(time.RFC3339, result.ExpiresAt); err == nil {
		fmt.Fprintf(os.Stderr, "The request expires %s.\n", t.Format(time.RFC3339))
	} else {
		fmt.Fprintf(os.Stderr, "The request expires %s.\n", result.ExpiresAt)
	}
	return nil
}

func runSubmit(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("flick submit", flag.ContinueOnError)
	filePath := flags.String("file", "", `Encrypt and send this file instead of text ("-" reads stdin)`)
	fileName := flags.String("name", "", fileNameUsage)
	credentialPath := flags.String("credential", "",
		`Send this credential JSON file instead of text (FLCR1 prefix optional; "-" reads stdin)`)
	serverFlag := addServerFlag(flags, "Flick server URL; a bare host gets https:// (default: taken from the link)")
	asJSON := flags.Bool("json", false, "Print the result as JSON")
	if err := flags.Parse(hoistFlags(flags, args)); err != nil {
		return err
	}
	if *fileName != "" && *filePath == "" {
		return errNameWithoutFile
	}
	if flags.NArg() < 1 {
		return errors.New("give the submission link (and optionally the text as one argument)")
	}
	if flags.NArg() > 2 {
		return errors.New("give the link and the text as one argument, or pipe the text on stdin")
	}

	link, err := flickcli.ParseSubmissionLink(flags.Arg(0))
	if err != nil {
		return err
	}
	base, err := serverFlag.given()
	if err != nil {
		return err
	}
	if base == "" {
		base = link.Origin
	}

	if *filePath != "" && *credentialPath != "" {
		return errors.New("send a file or a credential, not both")
	}
	opts := flickcli.SubmitOptions{Link: link}
	switch {
	case *filePath != "":
		file, name, err := openFileInput(*filePath, *fileName)
		if err != nil {
			return err
		}
		defer file.Close()
		opts.File = file
		opts.FileName = name
	case *credentialPath != "":
		if flags.NArg() > 1 {
			return errors.New("send a credential or text, not both")
		}
		data, err := readInput(*credentialPath)
		if err != nil {
			return err
		}
		opts.Credential = string(data)
	case flags.NArg() == 2:
		opts.Text = flags.Arg(1)
	case !term.IsTerminal(int(os.Stdin.Fd())):
		text, err := readText(nil, 0)
		if err != nil {
			return err
		}
		opts.Text = text
	default:
		text, err := promptSecretText()
		if err != nil {
			return err
		}
		opts.Text = text
	}

	result, err := flickcli.SubmitToRequest(ctx, newClient(base), opts)
	if err != nil {
		return err
	}

	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"generation": result.Generation,
			"state":      result.State,
			"note":       result.Note,
		})
	}
	if result.Note != "" {
		fmt.Fprintln(os.Stderr, "Note from the requester:")
		for _, line := range strings.Split(result.Note, "\n") {
			fmt.Fprintln(os.Stderr, "  "+line)
		}
	}
	fmt.Fprintf(os.Stderr, "Submitted (generation %d). The requester opens it with their private link.\n", result.Generation)
	return nil
}

func runReceive(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("flick receive", flag.ContinueOnError)
	statusOnly := flags.Bool("status", false, "Only report the request's state; never consume the reply")
	revoke := flags.Bool("revoke", false, "Cancel the request instead of opening the reply")
	output := flags.String("output", "", "Write the reply to this exact path")
	outputDir := flags.String("output-dir", ".", "Directory to save the reply into")
	reveal := flags.Bool("reveal", false,
		"Print the reply to stdout instead of saving it (text byte-exact; a credential as label: value lines; a file reply is always saved to disk)")
	asJSON := flags.Bool("json", false, "Print the result as JSON (values only together with -reveal)")
	serverFlag := addServerFlag(flags, "Flick server URL; a bare host gets https:// (default: taken from the link)")
	if err := flags.Parse(hoistFlags(flags, args)); err != nil {
		return err
	}
	if *reveal && *output != "" {
		return errors.New("choose one destination: -reveal for stdout or -output for a file")
	}

	raw := ""
	switch {
	case flags.NArg() == 1 && flags.Arg(0) != "-":
		raw = flags.Arg(0)
	case flags.NArg() == 0 || (flags.NArg() == 1 && flags.Arg(0) == "-"):
		// The retrieval link carries the only key; stdin keeps it out of shell history.
		if term.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New("give the retrieval link, or pipe it on stdin with -")
		}
		line, err := readLine()
		if err != nil {
			return err
		}
		raw = line
	default:
		return errors.New("give exactly one retrieval link")
	}

	link, err := flickcli.ParseRetrievalLink(raw)
	if err != nil {
		return err
	}
	base, err := serverFlag.given()
	if err != nil {
		return err
	}
	if base == "" {
		base = link.Origin
	}

	result, err := flickcli.ReceiveRequest(ctx, newClient(base), flickcli.ReceiveOptions{
		Link:       link,
		OutputPath: *output,
		OutputDir:  *outputDir,
		Reveal:     *reveal,
		StatusOnly: *statusOnly,
		Revoke:     *revoke,
	})
	if result.Opened != nil && errors.Is(err, flickcli.ErrOverInlineCap) {
		fmt.Fprintln(os.Stderr, "flick: the reply passed the inline text limit; it is secured below, but check the sender.")
		return finishOpened(*result.Opened, *reveal, *asJSON,
			map[string]any{"state": result.State, "expires_at": result.ExpiresAt, "over_inline_limit": true})
	}
	if result.Opened != nil && errors.Is(err, flickcli.ErrWriteAfterConsume) {
		return rescue(*result.Opened, err)
	}
	if err != nil {
		return err
	}

	if result.Opened != nil {
		return finishOpened(*result.Opened, *reveal, *asJSON, map[string]any{"state": result.State, "expires_at": result.ExpiresAt})
	}

	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"state":      result.State,
			"expires_at": result.ExpiresAt,
		})
	}
	fmt.Fprintf(os.Stderr, "Request state: %s (expires %s).\n", result.State, result.ExpiresAt)
	switch result.State {
	case "waiting":
		fmt.Fprintln(os.Stderr, "Nothing has been submitted yet; run again later.")
	case "uploading":
		fmt.Fprintln(os.Stderr, "A submission is uploading; run again in a moment.")
	case "consumed":
		fmt.Fprintln(os.Stderr, "The reply was already opened; a request never serves it twice.")
	case "cancelled":
		fmt.Fprintln(os.Stderr, "This request was cancelled.")
	}
	return nil
}

func openedJSON(result flickcli.OpenResult, reveal bool) (map[string]any, error) {
	out := map[string]any{"kind": result.Kind}
	switch {
	case result.Credential != nil:
		out["kind"] = "credential"
		out["credential"] = result.Credential.JSONMap(reveal)
		if result.WrittenPath != "" {
			out["saved"] = result.WrittenPath
		}
	case result.Kind == "file":
		out["saved"] = result.WrittenPath
		if result.Filename != "" {
			out["filename"] = result.Filename
		}
	default:
		if result.WrittenPath != "" {
			out["saved"] = result.WrittenPath
		}
		if reveal {
			out["text"] = string(result.Plaintext)
		}
	}
	return out, nil
}

// rescue saves a secret the server already consumed when its intended destination failed.
// Values go to a fresh 0600 file, never stdout; a file secret keeps its decrypted staging path.
func rescue(result flickcli.OpenResult, cause error) error {
	fmt.Fprintf(os.Stderr, "flick: %v\n", cause)

	switch {
	case result.RescuedPath != "":
		fmt.Fprintln(os.Stderr, "The secret is gone from the server. This is the only remaining copy.")
		fmt.Fprintf(os.Stderr, "Payload written to %s — move it somewhere safe now.\n", result.RescuedPath)
	case result.Kind != "file" && len(result.Plaintext) > 0:
		path, err := writeRescueFile(result.Plaintext)
		if err != nil {
			fmt.Fprintln(os.Stderr, "The secret is gone from the server, and its contents could not be saved either.")
			return fmt.Errorf("%w (and the payload could not be saved: %w)", cause, err)
		}
		fmt.Fprintln(os.Stderr, "The secret is gone from the server. This is the only remaining copy.")
		fmt.Fprintf(os.Stderr, "Payload written to %s — move it somewhere safe now.\n", path)
	default:
		fmt.Fprintln(os.Stderr, "The secret is gone from the server, and the file could not be saved while it was decrypted.")
	}
	return cause
}

// CreateTemp is already 0600; the rescue copy must not widen the payload's audience.
func writeRescueFile(plaintext []byte) (string, error) {
	file, err := os.CreateTemp("", "flick-rescue-*.txt")
	if err != nil {
		return "", err
	}
	if _, err := file.Write(plaintext); err != nil {
		file.Close()
		os.Remove(file.Name())
		return "", err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		os.Remove(file.Name())
		return "", err
	}
	return file.Name(), file.Close()
}

// "-" reads the credential payload from stdin; a path keeps it out of shell history.
func readInput(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(path)
}

func readText(args []string, limit int64) (string, error) {
	if len(args) > 1 {
		return "", errors.New("give the text as one argument, or pipe it on stdin")
	}
	if len(args) == 1 {
		if limit > 0 && int64(len(args[0])) > limit {
			return "", fmt.Errorf("text is too large (%d bytes; inline limit is %d bytes): send as a file with -file instead", len(args[0]), limit)
		}
		return args[0], nil
	}
	reader := io.Reader(os.Stdin)
	if limit > 0 {
		reader = io.LimitReader(os.Stdin, limit+1)
	}
	piped, err := io.ReadAll(reader)
	if err != nil {
		return "", err
	}
	if limit > 0 && int64(len(piped)) > limit {
		// Refused, not switched to a file: the recipient should get what the sender meant to send.
		return "", fmt.Errorf("piped text is over the %d-byte text limit; pipe it again with -file - (and -name to name the file) to send it as a file", limit)
	}
	text := string(piped)
	// Byte-exact like the receive side; blank input is refused like the web's emptiness check.
	if strings.TrimSpace(text) == "" {
		return "", errors.New("stdin was empty")
	}
	return text, nil
}

var errCancelled = errors.New("cancelled")

// Read without echo, like a passphrase, so the secret stays off screen and out of shell history.
func promptSecretText() (string, error) {
	// The reader stops at the first newline, so a pasted multi-line key would leak into the next prompt.
	fmt.Fprintln(os.Stderr,
		"Type or paste the secret on one line and press Enter. It is not echoed.")
	fmt.Fprintln(os.Stderr, "For anything multi-line, use -file or pipe it in instead.")
	text, err := promptHidden("Secret: ")
	if err != nil {
		return "", err
	}
	if text == "" {
		return "", errors.New("nothing to send")
	}
	return text, nil
}

// A bad answer is asked again: the secret was already typed without echo. Contract bounds are checked
// here so "999h" fails before the passphrase prompt.
func promptTTL(fallback time.Duration) (time.Duration, error) {
	for {
		fmt.Fprintf(os.Stderr, "Expires in [%s]: ", fallback)
		typed, err := readLine()
		if err != nil {
			return 0, err
		}
		if typed == "" {
			return fallback, nil
		}
		chosen, err := time.ParseDuration(typed)
		switch {
		case err != nil:
			fmt.Fprintf(os.Stderr, "%q is not a duration like 30m or 24h.\n", typed)
		case chosen < flickcli.MinTTL || chosen > flickcli.MaxTTL:
			fmt.Fprintf(os.Stderr, "A secret lives between %s and %s.\n", flickcli.MinTTL, flickcli.MaxTTL)
		default:
			return chosen, nil
		}
	}
}

func promptYesNo(label string) (bool, error) {
	fmt.Fprint(os.Stderr, label)
	typed, err := readLine()
	if err != nil {
		return false, err
	}
	answer := strings.ToLower(strings.TrimSpace(typed))
	return answer == "y" || answer == "yes", nil
}

// Byte at a time: a bufio.Reader would swallow input meant for the passphrase reader that follows.
// Ctrl-D on an empty line is a cancel, never "take the default".
func readLine() (string, error) {
	return readLineFrom(os.Stdin)
}

func readLineFrom(input io.Reader) (string, error) {
	line := make([]byte, 0, 32)
	buf := make([]byte, 1)
	for {
		read, err := input.Read(buf)
		if read > 0 {
			if buf[0] == '\n' {
				break
			}
			line = append(line, buf[0])
		}
		if errors.Is(err, io.EOF) {
			if len(line) == 0 {
				return "", errCancelled
			}
			break
		}
		if err != nil {
			return "", err
		}
	}
	return strings.TrimRight(string(line), "\r"), nil
}

func flagGiven(flags *flag.FlagSet, name string) bool {
	given := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == name {
			given = true
		}
	})
	return given
}

// Never accept the passphrase as a flag: arguments show up in ps and shell history.
func readNewPassphrase() (string, error) {
	if fromEnv, ok := os.LookupEnv("FLICK_PASSPHRASE"); ok {
		if fromEnv == "" {
			return "", errors.New("FLICK_PASSPHRASE is set but empty")
		}
		return fromEnv, nil
	}
	first, err := promptHidden("Passphrase: ")
	if err != nil {
		return "", err
	}
	second, err := promptHidden("Confirm passphrase: ")
	if err != nil {
		return "", err
	}
	if first != second {
		return "", errors.New("the two passphrases do not match")
	}
	if first == "" {
		return "", errors.New("passphrase must not be empty")
	}
	return first, nil
}

func readExistingPassphrase() (string, error) {
	if fromEnv, ok := os.LookupEnv("FLICK_PASSPHRASE"); ok {
		if fromEnv == "" {
			return "", errors.New("FLICK_PASSPHRASE is set but empty")
		}
		return fromEnv, nil
	}
	return promptHidden("Passphrase: ")
}

// Like age and gpg: when stdin carries the payload, the passphrase comes from the controlling terminal.
var openTerminal = func() (in, out *os.File, err error) {
	if runtime.GOOS != "windows" {
		tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			return nil, nil, err
		}
		return tty, tty, nil
	}
	// CONIN$ cannot display text, so the prompt goes to CONOUT$, as in age's internal/term.
	if in, err = os.OpenFile("CONIN$", os.O_RDWR, 0); err != nil {
		return nil, nil, err
	}
	if out, err = os.OpenFile("CONOUT$", os.O_WRONLY, 0); err != nil {
		in.Close()
		return nil, nil, err
	}
	return in, out, nil
}

func promptHidden(label string) (string, error) {
	in, out := os.Stdin, io.Writer(os.Stderr)
	if !term.IsTerminal(int(in.Fd())) {
		ttyIn, ttyOut, err := openTerminal()
		if err == nil {
			defer ttyIn.Close()
			if ttyOut != ttyIn {
				defer ttyOut.Close()
			}
		}
		if err != nil || !term.IsTerminal(int(ttyIn.Fd())) {
			return "", errors.New(
				"a passphrase is needed but there is no terminal to type it on; set FLICK_PASSPHRASE instead",
			)
		}
		in, out = ttyIn, ttyOut
	}
	// Never stdout, so `flick open ... > secret.txt` writes only the payload.
	fmt.Fprint(out, label)
	typed, err := term.ReadPassword(int(in.Fd()))
	fmt.Fprintln(out)
	if errors.Is(err, io.EOF) {
		// ReadPassword reports Ctrl-D as a read error; treat it as a cancel like every other prompt.
		return "", errCancelled
	}
	if err != nil {
		return "", fmt.Errorf("could not read that: %w", err)
	}
	return string(typed), nil
}

// Go's flag package stops at the first non-flag argument, so `flick open <link> -output-dir out` needs hoisting.
func hoistFlags(flags *flag.FlagSet, args []string) []string {
	hoisted := make([]string, 0, len(args))
	positional := make([]string, 0, len(args))

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			// Re-emit "--" so Parse still treats a dash-leading secret as positional.
			positional = append(positional, args[i:]...)
			break
		}
		if len(arg) < 2 || !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}

		hoisted = append(hoisted, arg)
		name := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
		name, _, hasInlineValue := strings.Cut(name, "=")
		if hasInlineValue || takesNoValue(flags, name) {
			continue
		}
		if i+1 < len(args) {
			i++
			hoisted = append(hoisted, args[i])
		}
	}
	return append(hoisted, positional...)
}

// The flag package signals bool flags through an unexported interface on the value.
func takesNoValue(flags *flag.FlagSet, name string) bool {
	found := flags.Lookup(name)
	if found == nil {
		return true
	}
	asBool, ok := found.Value.(interface{ IsBoolFlag() bool })
	return ok && asBool.IsBoolFlag()
}

// serverFlag is -server and its pre-0.4 name -url, which scripts written for cli/v0.3.0 still pass.
type serverFlag struct {
	server *string
	alias  *string
}

func addServerFlag(flags *flag.FlagSet, usage string) serverFlag {
	return serverFlag{
		server: flags.String("server", "", usage),
		alias:  flags.String("url", "", "Older name of -server"),
	}
}

// given is the server the command line named, normalized, or "" when it named none.
func (f serverFlag) given() (string, error) {
	switch {
	case *f.server != "" && *f.alias != "":
		return "", errors.New("pass -server or its older name -url, not both")
	case *f.server != "":
		return normalizeServer(*f.server)
	case *f.alias != "":
		return normalizeServer(*f.alias)
	default:
		return "", nil
	}
}

func (f serverFlag) orDefault() (string, error) {
	server, err := f.given()
	if err != nil || server != "" {
		return server, err
	}
	return defaultServer()
}

// FLICK_URL is the cli/v0.3.0 name, read only when FLICK_SERVER is unset.
func defaultServer() (string, error) {
	for _, name := range []string{"FLICK_SERVER", "FLICK_URL"} {
		if fromEnv := os.Getenv(name); fromEnv != "" {
			server, err := normalizeServer(fromEnv)
			if err != nil {
				return "", fmt.Errorf("%s: %w", name, err)
			}
			return server, nil
		}
	}
	return defaultAPIURL, nil
}

// A bare host means https://, so a typed "flick.example" never sends a secret over plain HTTP.
func normalizeServer(raw string) (string, error) {
	server := strings.TrimSpace(raw)
	if !strings.Contains(server, "://") {
		server = "https://" + server
	}
	parsed, err := url.Parse(server)
	switch {
	case err != nil:
		return "", fmt.Errorf("server %q is not a valid URL; give one like https://flick.example", raw)
	case parsed.Scheme != "https" && parsed.Scheme != "http":
		return "", fmt.Errorf("server %q starts with %s://; a server URL starts with https:// or http://", raw, parsed.Scheme)
	case parsed.Host == "":
		return "", fmt.Errorf("server %q has no host; give one like https://flick.example", raw)
	}
	if err := flickcli.RequireSecureTransport(parsed, raw, "server"); err != nil {
		return "", err
	}
	return strings.TrimRight(server, "/"), nil
}

// The recipient opens a -share-url link in a browser, which runs no crypto on a remote http:// page.
func checkShareURL(raw string) error {
	if raw == "" {
		return nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("-share-url %q is not a valid URL", raw)
	}
	return flickcli.RequireSecureTransport(parsed, raw, "-share-url")
}

func newClient(server string) *flickcli.Client {
	client := flickcli.NewClient(server, nil)
	client.SetUserAgent("flick-cli/" + clientVersion())
	return client
}

const fileNameUsage = `File name the recipient sees with -file (default: the file's own name, or "stdin" for -file -)`

var errNameWithoutFile = errors.New("-name applies only with -file")

// "-" reads stdin so binary output can be piped in without a temporary file on disk.
func openFileInput(path, name string) (io.ReadCloser, string, error) {
	var file io.ReadCloser
	fileName := fileNameOf(path)
	if path == "-" {
		if term.IsTerminal(int(os.Stdin.Fd())) {
			return nil, "", errors.New("-file - reads the file from stdin, so pipe it in: tar czf - dir | flick send -file - -name dir.tgz")
		}
		file, fileName = io.NopCloser(os.Stdin), "stdin"
	} else {
		opened, err := os.Open(path)
		if err != nil {
			return nil, "", err
		}
		file = opened
	}
	if name != "" {
		fileName = fileNameOf(name)
	}
	return file, fileName, nil
}

// The full path is local context the sender may not want to disclose.
func fileNameOf(path string) string {
	base := filepath.Base(path)
	if base == "." || base == string(filepath.Separator) {
		return "flick-file"
	}
	return base
}

func clientVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "unknown"
}

// liveSendInput is what flick send -live read from its command line.
type liveSendInput struct {
	filePath       string
	fileName       string
	credentialPath string
	confirm        string
	args           []string
	asJSON         bool
}

func sendLive(ctx context.Context, client *flickcli.Client, input liveSendInput) error {
	opts := flickcli.LiveSendOptions{}
	var pick func(pending []flickcli.PipePending) (flickcli.LiveDecision, error)
	switch {
	case input.confirm == "auto":
	case pipeConfirmArg(input.confirm) != "":
		want := pipeConfirmArg(input.confirm)
		pick = func(pending []flickcli.PipePending) (flickcli.LiveDecision, error) {
			for _, conn := range pending {
				if conn.VerifyCode == want {
					return flickcli.LiveDecision{Action: "send", ConnectionID: conn.ConnectionID}, nil
				}
			}
			return flickcli.LiveDecision{Action: "wait"}, nil
		}
	case input.confirm == "":
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New(
				"no terminal to confirm the receiver; pass -confirm auto, or -confirm with the 3-digit number the receiver reads out")
		}
		pick = func(pending []flickcli.PipePending) (flickcli.LiveDecision, error) {
			return promptLivePick(ctx, pending)
		}
	default:
		return fmt.Errorf("-confirm must be \"auto\" or a 3-digit number, not %q", input.confirm)
	}

	switch {
	case input.filePath != "":
		if len(input.args) > 0 {
			return errors.New("send a file or text, not both")
		}
		if input.credentialPath != "" {
			return errors.New("send a file or a credential, not both")
		}
		file, name, err := openFileInput(input.filePath, input.fileName)
		if err != nil {
			return err
		}
		defer file.Close()
		opts.File = file
		opts.FileName = name
	case input.credentialPath != "":
		if len(input.args) > 0 {
			return errors.New("send a credential or text, not both")
		}
		data, err := readInput(input.credentialPath)
		if err != nil {
			return err
		}
		opts.Credential = string(data)
	case len(input.args) == 1:
		opts.Text = input.args[0]
	case len(input.args) > 1:
		return errors.New("give the text as one argument, or pipe it on stdin")
	case !term.IsTerminal(int(os.Stdin.Fd())):
		text, err := readText(nil, 0)
		if err != nil {
			return err
		}
		opts.Text = text
	default:
		text, err := promptSecretText()
		if err != nil {
			return err
		}
		opts.Text = text
	}
	opts.Pick = pick
	opts.Started = func(session flickcli.PipeSession) error {
		// Twin of the web's /#code= link (web/src/lib/components/SiteHeader.svelte), which opens its Enter Code dialog.
		receiveURL := client.BaseURL() + "/#code=" + session.Code
		if input.asJSON {
			// The code is needed before the transfer ends, so it goes to stderr and stdout stays one JSON object.
			fmt.Fprintf(os.Stderr, "Live transfer code: %s (expires in %d seconds). Receive it at %s\n",
				session.Code, session.ExpiresIn, receiveURL)
			return nil
		}
		if err := printLine(session.Code); err != nil {
			return fmt.Errorf("the live code could not be written to stdout, so nothing was sent: %w", err)
		}
		fmt.Fprintln(os.Stderr, "Receive it with either:")
		fmt.Fprintf(os.Stderr, "  Browser   %s\n", receiveURL)
		fmt.Fprintf(os.Stderr, "  Terminal  flick open '%s'\n", receiveURL)
		fmt.Fprintf(os.Stderr, "The code expires in %d seconds. Nothing is stored on the server.\n", session.ExpiresIn)
		fmt.Fprintln(os.Stderr, "Waiting for a device...")
		return nil
	}

	result, err := flickcli.LiveSend(ctx, client, opts)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr, "Cancelled. The code no longer works.")
		}
		return err
	}
	if input.asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"code":              result.Code,
			"bytes_transferred": result.BytesTransferred,
			"verify_code":       result.VerifyCode,
		})
	}
	fmt.Fprintf(os.Stderr, "Sent to the device that read out %s (%d bytes). The transfer is gone from the server.\n",
		result.VerifyCode, result.BytesTransferred)
	return nil
}

// promptLivePick renders the waiting rows and reads the 3-digit number the
// receiver read out; "d<nnn>" declines that device and an empty line keeps waiting.
// A terminal read does not return on a signal, so the line is read beside the
// context and Ctrl-C cancels the session without waiting for Enter.
func promptLivePick(ctx context.Context, pending []flickcli.PipePending) (flickcli.LiveDecision, error) {
	fmt.Fprintln(os.Stderr, "Devices waiting:")
	for _, conn := range pending {
		fmt.Fprintf(os.Stderr, "  %s  %s (waiting %ds)\n", conn.VerifyCode, conn.Device, conn.ConnectedSeconds)
	}
	fmt.Fprint(os.Stderr, "Which number does your receiver see? [d<nnn> to decline, Enter to keep waiting]: ")

	type answer struct {
		line string
		err  error
	}
	stdin := os.Stdin
	read := make(chan answer, 1)
	go func() {
		line, err := readLineFrom(stdin)
		read <- answer{line, err}
	}()
	var typed string
	var err error
	select {
	case got := <-read:
		typed, err = got.line, got.err
	case <-ctx.Done():
		return flickcli.LiveDecision{}, ctx.Err()
	}
	if err != nil {
		return flickcli.LiveDecision{}, err
	}
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return flickcli.LiveDecision{Action: "wait"}, nil
	}
	if declined, ok := strings.CutPrefix(typed, "d"); ok {
		if want := pipeConfirmArg(declined); want != "" {
			for _, conn := range pending {
				if conn.VerifyCode == want {
					return flickcli.LiveDecision{Action: "decline", ConnectionID: conn.ConnectionID}, nil
				}
			}
		}
		return flickcli.LiveDecision{Action: "wait"}, nil
	}
	if want := pipeConfirmArg(typed); want != "" {
		for _, conn := range pending {
			if conn.VerifyCode == want {
				return flickcli.LiveDecision{Action: "send", ConnectionID: conn.ConnectionID}, nil
			}
		}
		fmt.Fprintf(os.Stderr, "No device is showing %s.\n", want)
	}
	return flickcli.LiveDecision{Action: "wait"}, nil
}

func pipeConfirmArg(value string) string {
	if len(value) == 3 && strings.Trim(value, "0123456789") == "" {
		return value
	}
	return ""
}

// runJoin is the cli/v0.3.0 name of flick open <code>; unlike flick open it takes only a live code.
func runJoin(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("flick join", flag.ContinueOnError)
	opened := addOpenFlags(flags)
	if err := flags.Parse(hoistFlags(flags, args)); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("give exactly one 6-digit live transfer code")
	}
	if err := opened.checkDestination(); err != nil {
		return err
	}
	server, err := opened.server.given()
	if err != nil {
		return err
	}
	live, isLive, err := flickcli.ParseLiveLink(flags.Arg(0))
	if err != nil {
		return err
	}
	if !isLive {
		return errors.New("a live transfer code is six digits")
	}
	return joinLive(ctx, live, server, opened)
}

// joinLive receives a live transfer; server is the -server value, else the
// code link's origin, else the configured default.
func joinLive(ctx context.Context, live flickcli.LiveLink, server string, opened openFlags) error {
	if server == "" {
		server = live.Origin
	}
	if server == "" {
		var err error
		if server, err = defaultServer(); err != nil {
			return err
		}
	}
	code := live.Code
	reveal, asJSON := *opened.reveal, *opened.asJSON

	result, err := flickcli.LiveJoin(ctx, newClient(server), flickcli.LiveJoinOptions{
		Code:       code,
		OutputPath: *opened.output,
		OutputDir:  *opened.outputDir,
		Reveal:     reveal,
		Connected: func(verifyCode string, expiresIn int) error {
			fmt.Fprintf(os.Stderr, "Read this to the sender: %s\n", verifyCode)
			fmt.Fprintf(os.Stderr, "Waiting for the sender to send (expires in %d seconds)...\n", expiresIn)
			return nil
		},
	})
	if errors.Is(err, flickcli.ErrOverInlineCap) {
		fmt.Fprintln(os.Stderr, "flick: the live payload passed the inline text limit; it is secured below, but check the sender.")
		return finishOpened(result, reveal, asJSON, map[string]any{"code": code, "over_inline_limit": true})
	}
	if errors.Is(err, flickcli.ErrWriteAfterConsume) {
		return rescue(result, err)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr, "Disconnected from the waiting room.")
		}
		return err
	}

	return finishOpened(result, reveal, asJSON, map[string]any{"code": code})
}

// reportOpenedResult is reportOpened for every command that opens a payload:
// under -json stdout is exactly one object, whatever branch reported it.
// Values appear in that object only together with reveal.
func reportOpenedResult(result flickcli.OpenResult, reveal, asJSON bool, extra map[string]any) error {
	if !asJSON {
		return reportOpened(result, reveal)
	}
	out, err := openedJSON(result, reveal)
	if err != nil {
		return err
	}
	for key, value := range extra {
		out[key] = value
	}
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		if reveal && result.WrittenPath == "" {
			return fmt.Errorf("%w: %w", flickcli.ErrWriteAfterConsume, err)
		}
		return undeliveredResult(result, err)
	}
	return nil
}

// undeliveredResult reports a stdout that could not carry the outcome. No value
// of the payload was on it, so there is nothing to rescue: what was opened is
// on disk at WrittenPath, or the object carried no such value.
func undeliveredResult(result flickcli.OpenResult, err error) error {
	if result.WrittenPath == "" {
		return fmt.Errorf("write the result to stdout: %w", err)
	}
	return fmt.Errorf("the payload was saved to %s, but its result could not be written to stdout: %w",
		result.WrittenPath, err)
}
