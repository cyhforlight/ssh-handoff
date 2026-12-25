package main

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"
)

const childIOWaitDelay = 100 * time.Millisecond

const timeoutWarning = "Command timed out locally. Do not retry yet. Actively inspect the remote host for the process or process tree started by this command. If confidently identified, terminate it and verify that it has exited so the SSH session slot can be released. If no new channel can be opened, ask the user to clean it up from the original shell or reconnect. Do not terminate unrelated or ambiguous processes."

// A run uses a single pair of exec writers or one shared Shell writer.
// Check failure after the client and all its output copies have stopped.
type commandOutput interface {
	execWriters() (stdout, stderr io.Writer)
	shellWriter() io.Writer
	failure() error
}

func executeSession(
	session *session,
	remoteCommand string,
	timeout time.Duration,
	output commandOutput,
) (runStatus, error) {
	if strings.TrimSpace(remoteCommand) == "" {
		return runStatus{}, errors.New("command must not be empty")
	}
	if strings.ContainsRune(remoteCommand, 0) {
		return runStatus{}, errors.New("command must not contain NUL")
	}
	if err := checkSession(session); err != nil {
		return runStatus{}, err
	}

	status := runStatus{Session: session.ID, Mode: session.Mode}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var err error
	if session.Mode == modeShellPTY {
		cmd := newShellCommand(ctx, session)
		cmd.Stdout = writerOnly{output.shellWriter()}
		cmd.Stderr = cmd.Stdout
		err = runShellPTY(cmd, remoteCommand)
	} else {
		stdout, stderr := output.execWriters()
		err = runExec(ctx, session, remoteCommand, execIO{stdout: stdout, stderr: stderr})
	}

	if outputErr := output.failure(); outputErr != nil {
		return runStatus{}, outputErr
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		status.TimedOut = true
		status.Warning = timeoutWarning
		return status, nil
	}
	exitCode, err := processExitCode(err)
	if err != nil {
		return runStatus{}, err
	}
	status.ExitCode = &exitCode
	return status, nil
}

func processExitCode(err error) (int, error) {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode(), nil
	}
	return 0, err
}

type execIO struct {
	stdin          io.Reader
	stdout, stderr io.Writer
}

type readerOnly struct{ io.Reader }
type writerOnly struct{ io.Writer }

func (streams execIO) run(cmd *exec.Cmd) error {
	// Keep I/O errors visible in Go even for *os.File, which os/exec
	// would otherwise pass directly to the SSH client.
	if streams.stdin != nil {
		cmd.Stdin = readerOnly{streams.stdin}
	}
	if streams.stdout != nil {
		cmd.Stdout = writerOnly{streams.stdout}
	}
	if streams.stderr != nil {
		cmd.Stderr = writerOnly{streams.stderr}
	}
	return cmd.Run()
}

func runShellPTY(cmd *exec.Cmd, command string) error {
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	// Keep stdin open until the shell exits. Wait must run concurrently so
	// it can close the pipe even if a large write is blocked at timeout.
	done := make(chan error)
	go func() { done <- cmd.Wait() }()
	_, inputErr := io.WriteString(input, strings.TrimRight(command, "\n")+"\nexit\n")
	if inputErr != nil {
		_ = input.Close()
	}
	return cmp.Or(<-done, inputErr)
}
