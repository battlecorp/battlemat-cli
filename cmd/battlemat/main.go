// Command battlemat is the command line for Battlemat.
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/battlecorp/battlemat-cli/internal/app"
)

// version is the CLI's version: what "battlemat version" prints, and what a
// build with "go install" has. A release is built from the tag of the same
// number (v0.1.0), which the release workflow checks.
var version = "0.1.0"

func main() {
	program := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if program == "" || program == "." {
		program = "battlemat"
	}
	a := &app.App{
		Program: program, Version: version,
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		StdinTTY:  term.IsTerminal(int(os.Stdin.Fd())),
		StdoutTTY: term.IsTerminal(int(os.Stdout.Fd())),
		StderrTTY: term.IsTerminal(int(os.Stderr.Fd())),
		Env:       os.Getenv,
		ReadSecret: func(prompt string) (string, error) {
			fmt.Fprint(os.Stderr, prompt)
			// The terminal stops showing what is typed while the secret is
			// read. If the program is interrupted meanwhile, it is put back.
			if state, err := term.GetState(int(os.Stdin.Fd())); err == nil {
				hidden.set(state)
				defer hidden.set(nil)
			}
			secret, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stderr)
			return string(secret), err
		},
		OpenBrowser: openBrowser,
		Edit:        edit,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	done := make(chan int, 1)
	go func() { done <- a.Run(ctx, os.Args[1:]) }()
	select {
	case code := <-done:
		stop()
		os.Exit(code)
	case <-ctx.Done():
		// Interrupted. A command that is waiting on the network sees it
		// and ends itself. One that is waiting on the keyboard or on stdin
		// (a prompt, the MCP server between calls) cannot, and is ended.
		select {
		case code := <-done:
			os.Exit(code)
		case <-time.After(500 * time.Millisecond):
			hidden.restore()
			os.Exit(130)
		}
	}
}

// hidden is the terminal's state from before a secret was being read, to
// put back if the program ends in the middle of reading it.
var hidden terminalState

type terminalState struct {
	mu    sync.Mutex
	state *term.State
}

func (t *terminalState) set(state *term.State) {
	t.mu.Lock()
	t.state = state
	t.mu.Unlock()
}

func (t *terminalState) restore() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state != nil {
		term.Restore(int(os.Stdin.Fd()), t.state)
		fmt.Fprintln(os.Stderr)
	}
}

// openBrowser opens an address in the user's browser.
func openBrowser(address string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", address).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", address).Start()
	}
	return exec.Command("xdg-open", address).Start()
}

// edit opens a file in the user's editor and waits for it to close.
func edit(path string) error {
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
		if runtime.GOOS == "windows" {
			editor = "notepad"
		}
	}
	// An editor may be given with arguments ("code --wait").
	parts := strings.Fields(editor)
	cmd := exec.Command(parts[0], append(parts[1:], path)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
