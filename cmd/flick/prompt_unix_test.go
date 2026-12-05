//go:build linux || darwin

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPromptHiddenWritesThePromptToTheTerminalOutputHandle(t *testing.T) {
	withTimeout(t, 30*time.Second)
	master, in := openPTY(t)
	out, err := os.Create(filepath.Join(t.TempDir(), "terminal-output"))
	if err != nil {
		t.Fatalf("create output file: %v", err)
	}
	if _, err := master.WriteString("typed passphrase\n"); err != nil {
		t.Fatalf("type into the terminal: %v", err)
	}
	original := openTerminal
	t.Cleanup(func() { openTerminal = original })
	openTerminal = func() (*os.File, *os.File, error) { return in, out, nil }

	var typed string
	withStdin(t, "piped payload", func() {
		if typed, err = promptHidden("Passphrase: "); err != nil {
			t.Fatalf("promptHidden: %v", err)
		}
	})

	if typed != "typed passphrase" {
		t.Errorf("typed = %q, want %q", typed, "typed passphrase")
	}
	written, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatalf("read output file: %v", err)
	}
	if string(written) != "Passphrase: \n" {
		t.Errorf("output handle got %q, want the prompt %q (on Windows the input handle CONIN$ cannot show it)", written, "Passphrase: \n")
	}
	for name, f := range map[string]*os.File{"input": in, "output": out} {
		if err := f.Close(); !errors.Is(err, os.ErrClosed) {
			t.Errorf("closing the %s handle again: err = %v, want os.ErrClosed (promptHidden must close it)", name, err)
		}
	}
}
