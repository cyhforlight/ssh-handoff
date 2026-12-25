//go:build linux || darwin

package main

import (
	"cmp"
	"errors"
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
	terminal, err := pty.Start(cmd)
	if err != nil {
		writeTextf(stderr, "ssh-handoff open: %v\n", err)
		return 2
	}
	defer func() { _ = terminal.Close() }()

	terminate := func() { _ = cmd.Process.Signal(unix.SIGTERM) }
	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, unix.SIGTERM, unix.SIGHUP, unix.SIGPIPE)
	defer signal.Stop(shutdown)

	previousState, err := term.MakeRaw(int(stdin.Fd()))
	if err != nil {
		terminate()
		writeTextf(stderr, "ssh-handoff open: %v\n", err)
		return 2
	}
	defer term.Restore(int(stdin.Fd()), previousState) //nolint:errcheck // best effort during terminal teardown
	_ = pty.InheritSize(stdin, terminal)

	input := make(chan []byte, 1)
	inputErrors := make(chan error, 1)
	go readTerminalInput(stdin, input, inputErrors)

	outputDone := relayTerminalOutput(stdout, terminal, terminate)
	processDone := make(chan error, 1)
	go func() {
		waitErr := cmd.Wait()
		processDone <- cmp.Or(<-outputDone, waitErr)
	}()

	resize := make(chan os.Signal, 1)
	signal.Notify(resize, unix.SIGWINCH)
	defer signal.Stop(resize)

	controller := handoffController{remote: terminal}

	for {
		select {
		case data := <-input:
			changed, inputErr := controller.handleInput(data)
			if inputErr != nil {
				terminate()
				writeTextf(stderr, "\r\nssh-handoff: write session: %v\r\n", inputErr)
				return 2
			}
			if changed {
				writeText(stderr, controller.handoffMessage(session.ID))
			}
		case <-controller.keepaliveTick:
			if err := controller.writeNoop(); err != nil {
				terminate()
				writeTextf(stderr, "\r\nssh-handoff: keepalive: %v\r\n", err)
				return 2
			}
		case <-resize:
			_ = pty.InheritSize(stdin, terminal)
		case <-shutdown:
			terminate()
		case inputErr := <-inputErrors:
			if inputErr != nil && !errors.Is(inputErr, io.EOF) {
				writeTextf(stderr, "\r\nssh-handoff: %v\r\n", inputErr)
			}
			terminate()
		case waitErr := <-processDone:
			if waitErr == nil {
				return 0
			}
			if exitError, ok := errors.AsType[*exec.ExitError](waitErr); ok {
				return exitError.ExitCode()
			}
			writeTextf(stderr, "\r\nssh-handoff: %v\r\n", waitErr)
			return 2
		}
	}
}
