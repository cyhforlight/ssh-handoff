//go:build windows

package main

import (
	"cmp"
	"context"
	"io"
	"os"
	"os/signal"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

const noopCommand = ":\r"

func serveOpenSession(
	registry *sessionRegistry,
	session *session,
	stdin *os.File,
	stdout,
	stderr io.Writer,
) int {
	if !term.IsTerminal(int(stdin.Fd())) {
		writeText(stderr, "ssh-handoff open: stdin must be a terminal\n")
		return 2
	}
	path, err := resolvePlinkPath()
	if err != nil {
		writeTextf(stderr, "ssh-handoff open: %v\n", err)
		return 2
	}
	session.Platform.PlinkPath = path
	if err := createPlinkProfiles(session.ID); err != nil {
		writeTextf(stderr, "ssh-handoff open: %v\n", err)
		return 2
	}

	checkContext, cancelCheck := context.WithTimeout(context.Background(), 5*time.Second)
	exists, _, err := plinkShareExists(checkContext, session)
	cancelCheck()
	if err != nil {
		writeTextf(stderr, "ssh-handoff open: check existing Plink connection: %v\n", err)
		return 2
	}
	if exists {
		writeTextf(
			stderr,
			"ssh-handoff open: a shared Plink connection already exists for %s\n",
			session.Connection.targetLabel(),
		)
		return 2
	}

	width, height := 80, 24
	consoleOutput, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err == nil {
		defer func() { _ = consoleOutput.Close() }()
		if currentWidth, currentHeight, sizeErr := term.GetSize(int(consoleOutput.Fd())); sizeErr == nil {
			width, height = currentWidth, currentHeight
		}
	}
	restoreVirtualTerminal, virtualTerminalErr := enableVirtualTerminalOutput(consoleOutput)
	if virtualTerminalErr != nil {
		writeText(stderr, "ssh-handoff open: warning: this console cannot render ANSI escape sequences; the relayed terminal output may look garbled. Windows Terminal is recommended.\n")
	}
	defer restoreVirtualTerminal()
	restoreCodePages, err := useUTF8Console()
	if err != nil {
		writeTextf(stderr, "ssh-handoff open: configure UTF-8 console: %v\n", err)
		return 2
	}
	defer restoreCodePages()

	pty, err := startWindowsPTY(
		session.Platform.PlinkPath,
		plinkMasterArgs(session),
		width,
		height,
	)
	if err != nil {
		writeTextf(stderr, "ssh-handoff open: %v\n", err)
		return 2
	}
	defer pty.Close()
	terminal := interactiveTerminal{
		windowsPTY:    pty,
		consoleOutput: consoleOutput,
		width:         width,
		height:        height,
		done:          make(chan terminalResult, 1),
	}
	session.Platform.PlinkPID = terminal.PID()
	session.Platform.PlinkCreationTime = terminal.CreationTime()

	outputDone := relayTerminalOutput(stdout, terminal.Output, terminal.Terminate)
	go func() {
		exitCode, waitErr := terminal.Wait()
		if exitCode < 0 || exitCode > 255 {
			exitCode = 1
		}
		terminal.done <- terminalResult{exitCode: exitCode, err: cmp.Or(<-outputDone, waitErr)}
	}()

	if err := waitForPlinkShare(session, 2*time.Second); err != nil {
		terminal.abort()
		writeTextf(stderr, "ssh-handoff open: Plink connection sharing is unavailable: %v\n", err)
		return 2
	}

	if err := registry.write(session); err != nil {
		terminal.abort()
		writeTextf(stderr, "ssh-handoff open: %v\n", err)
		return 2
	}

	previousState, err := term.MakeRaw(int(stdin.Fd()))
	if err != nil {
		terminal.abort()
		writeTextf(stderr, "ssh-handoff open: %v\n", err)
		return 2
	}
	defer term.Restore(int(stdin.Fd()), previousState) //nolint:errcheck // best effort during terminal teardown

	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt)
	defer signal.Stop(shutdown)

	if consoleOutput != nil {
		terminal.resize = time.Tick(250 * time.Millisecond)
	}
	return terminal.interact(session.ID, stdin, stderr, shutdown)
}

type interactiveTerminal struct {
	*windowsPTY
	consoleOutput *os.File
	width, height int
	resize        <-chan time.Time
	done          chan terminalResult
}

func (t *interactiveTerminal) syncSize(_ *os.File) {
	width, height, err := term.GetSize(int(t.consoleOutput.Fd()))
	if err != nil || (width == t.width && height == t.height) {
		return
	}
	if err := t.Resize(width, height); err == nil {
		t.width, t.height = width, height
	}
}

// ConPTY handles must outlive both Wait and the output reader.
func (t *interactiveTerminal) abort() {
	t.Terminate()
	<-t.done
}

// enableVirtualTerminalOutput turns on ANSI escape sequence processing for
// the console output buffer. The ConPTY relay emits CSI/OSC sequences that a
// classic console host prints as literal text unless this flag is set.
// A nil or non-console handle is a no-op. The caller uses CONOUT$, which still
// refers to the attached console when stdout is redirected.
func enableVirtualTerminalOutput(consoleOutput *os.File) (func(), error) {
	if consoleOutput == nil {
		return func() {}, nil
	}
	console := windows.Handle(consoleOutput.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(console, &mode); err != nil {
		return func() {}, nil
	}
	if err := windows.SetConsoleMode(console, mode|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
		return func() {}, err
	}
	return func() { _ = windows.SetConsoleMode(console, mode) }, nil
}

func useUTF8Console() (func(), error) {
	inputCodePage, err := windows.GetConsoleCP()
	if err != nil {
		return nil, err
	}
	outputCodePage, err := windows.GetConsoleOutputCP()
	if err != nil {
		return nil, err
	}
	if err := windows.SetConsoleCP(65001); err != nil {
		return nil, err
	}
	if err := windows.SetConsoleOutputCP(65001); err != nil {
		_ = windows.SetConsoleCP(inputCodePage)
		return nil, err
	}
	return func() {
		_ = windows.SetConsoleCP(inputCodePage)
		_ = windows.SetConsoleOutputCP(outputCodePage)
	}, nil
}
