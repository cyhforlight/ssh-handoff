//go:build linux || darwin

package main

import (
	"cmp"
	"io"
	"os"
	"os/exec"
	"os/signal"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

const noopCommand = ":\n"

func serveOpenSession(_ *sessionRegistry, session *session, stdin *os.File, stdout, stderr io.Writer) int {
	if !term.IsTerminal(int(stdin.Fd())) {
		writeText(stderr, "ssh-handoff open: stdin must be a terminal\n")
		return 2
	}
	_ = os.Remove(session.Platform.ControlPath)
	cmd := exec.Command("ssh", sshMasterArgs(session)...)
	ptyFile, err := pty.Start(cmd)
	if err != nil {
		writeTextf(stderr, "ssh-handoff open: %v\n", err)
		return 2
	}
	defer func() { _ = ptyFile.Close() }()

	terminal := interactiveTerminal{
		Input:   ptyFile,
		process: cmd.Process,
		resize:  make(chan os.Signal, 1),
		done:    make(chan terminalResult, 1),
	}
	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, unix.SIGTERM, unix.SIGHUP, unix.SIGPIPE)
	defer signal.Stop(shutdown)

	previousState, err := term.MakeRaw(int(stdin.Fd()))
	if err != nil {
		terminal.Terminate()
		writeTextf(stderr, "ssh-handoff open: %v\n", err)
		return 2
	}
	defer term.Restore(int(stdin.Fd()), previousState) //nolint:errcheck // best effort during terminal teardown
	signal.Notify(terminal.resize, unix.SIGWINCH)
	defer signal.Stop(terminal.resize)
	terminal.syncSize(stdin)

	outputDone := relayTerminalOutput(stdout, ptyFile, terminal.Terminate)
	go func() {
		exitCode, waitErr := processExitCode(cmd.Wait())
		terminal.done <- terminalResult{exitCode: exitCode, err: cmp.Or(<-outputDone, waitErr)}
	}()

	return terminal.interact(session.ID, stdin, stderr, shutdown)
}

type interactiveTerminal struct {
	Input   *os.File
	process *os.Process
	resize  chan os.Signal
	done    chan terminalResult
}

func (t *interactiveTerminal) syncSize(stdin *os.File) {
	_ = pty.InheritSize(stdin, t.Input)
}

func (t *interactiveTerminal) Terminate() {
	_ = t.process.Signal(unix.SIGTERM)
}

func (t *interactiveTerminal) abort() {
	t.Terminate()
}
