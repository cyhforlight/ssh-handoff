package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"time"
)

const (
	keepaliveInterval = 10 * time.Minute
	handoffByte       = byte(0x1d) // Ctrl-]
)

type terminalResult struct {
	exitCode int
	err      error
}

func (terminal *interactiveTerminal) interact(
	sessionID string,
	stdin *os.File,
	stderr io.Writer,
	shutdown <-chan os.Signal,
) int {
	input := readTerminalInput(stdin)

	controller := handoffController{remote: terminal.Input}
	for {
		select {
		case read := <-input:
			changed, err := controller.handleInput(read.data)
			if err != nil {
				terminal.abort()
				writeTextf(stderr, "\r\nssh-handoff: write session: %v\r\n", err)
				return 2
			}
			if changed {
				writeText(stderr, controller.handoffMessage(sessionID))
			}
			if read.err != nil {
				if !errors.Is(read.err, io.EOF) {
					writeTextf(stderr, "\r\nssh-handoff: %v\r\n", read.err)
				}
				terminal.Terminate()
			}
		case <-controller.keepaliveTick:
			if err := controller.writeNoop(); err != nil {
				terminal.abort()
				writeTextf(stderr, "\r\nssh-handoff: keepalive: %v\r\n", err)
				return 2
			}
		case <-terminal.resize:
			terminal.syncSize(stdin)
		case <-shutdown:
			terminal.Terminate()
		case result := <-terminal.done:
			if result.err != nil {
				writeTextf(stderr, "\r\nssh-handoff: %v\r\n", result.err)
				return 2
			}
			return result.exitCode
		}
	}
}

type handoffController struct {
	remote        io.Writer
	keepaliveTick <-chan time.Time
}

func (controller *handoffController) managed() bool {
	return controller.keepaliveTick != nil
}

func (controller *handoffController) handleInput(input []byte) (bool, error) {
	managed, changed := controller.managed(), false
	for {
		segment, rest, toggle := bytes.Cut(input, []byte{handoffByte})
		if !managed && len(segment) != 0 {
			if _, err := controller.remote.Write(segment); err != nil {
				return changed, err
			}
		}
		if !toggle {
			break
		}
		if err := controller.writeNoop(); err != nil {
			return changed, err
		}
		managed = !managed
		changed = true
		input = rest
	}

	if changed {
		controller.keepaliveTick = nil
		if managed {
			controller.keepaliveTick = time.Tick(keepaliveInterval)
		}
	}
	return changed, nil
}

func (controller *handoffController) handoffMessage(sessionID string) string {
	if controller.managed() {
		return "\r\n[ssh-handoff] " + sessionID + " 已托管；按 Ctrl-] 恢复交互。\r\n"
	}
	return "\r\n[ssh-handoff] " + sessionID + " 已恢复交互；按 Ctrl-] 再次托管。\r\n"
}

func (controller *handoffController) writeNoop() error {
	_, err := io.WriteString(controller.remote, noopCommand)
	return err
}

type terminalRead struct {
	data []byte
	err  error
}

func readTerminalInput(input io.Reader) <-chan terminalRead {
	reads := make(chan terminalRead, 1)
	go func() {
		buffer := make([]byte, 4*1024)
		for {
			n, err := input.Read(buffer)
			reads <- terminalRead{data: bytes.Clone(buffer[:n]), err: err}
			if err != nil {
				return
			}
		}
	}()
	return reads
}

// A closed PTY can report a read error instead of EOF. Report stdout
// failures separately and keep draining during shutdown: ClosePseudoConsole
// may block if its output pipe fills.
func relayTerminalOutput(stdout io.Writer, terminal io.Reader, terminate func()) <-chan error {
	done := make(chan error, 1)
	go func() {
		buffer := make([]byte, 32*1024)
		var outputErr error
		for {
			n, readErr := terminal.Read(buffer)
			if n > 0 && outputErr == nil {
				_, outputErr = stdout.Write(buffer[:n])
				if outputErr != nil {
					terminate()
				}
			}
			if readErr != nil {
				done <- outputErr
				return
			}
		}
	}()
	return done
}
