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

func executeSession(
	session *session,
	remoteCommand string,
	timeout time.Duration,
	emit outputSink,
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

	cmd, cleanup, err := newSessionCommand(ctx, session, remoteCommand)
	if err != nil {
		return runStatus{}, err
	}
	if cleanup != nil {
		defer cleanup()
	}

	streams := newSerializedOutput(emit)
	if session.Mode == modeShellPTY {
		writer := streams.writer(streamOutput)
		cmd.Stdout, cmd.Stderr = writer, writer
		err = runShellPTY(cmd, remoteCommand)
	} else {
		cmd.Stdout = streams.writer(streamStdout)
		cmd.Stderr = streams.writer(streamStderr)
		// Run waits for its output copies, so no emit call outlives it.
		err = cmd.Run()
	}

	if outputErr := streams.failure(); outputErr != nil {
		return runStatus{}, outputErr
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		status.TimedOut = true
		status.Warning = timeoutWarning
		return status, nil
	}
	exitCode := 0
	if err != nil {
		exitError, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			return runStatus{}, err
		}
		exitCode = exitError.ExitCode()
	}
	status.ExitCode = &exitCode
	return status, nil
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
