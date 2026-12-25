//go:build linux || darwin

package main

import (
	"cmp"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const openUsage = directOpenUsage + "\n  ssh-handoff open --profile NAME [--mode exec|shell-pty] [--note NOTE]"

const platformOpenHelp = `  --profile NAME    使用 ~/.ssh/config 中的 OpenSSH 主机别名

--profile 不能与 --host、--user、--port 或 --identity 同时使用。
`

func validatePlatformConnection(connectionSpec) error {
	return nil
}

// Each OpenSSH master has its own control socket, even for identical targets.
func checkPendingTarget(connectionSpec, []*session) error {
	return nil
}

func sshTargetArgs(connection connectionSpec) []string {
	if connection.Profile != "" {
		return []string{"--", connection.Profile}
	}
	arguments := []string{
		"-p", strconv.Itoa(connection.Port),
		"-l", connection.User,
	}
	if connection.Identity != "" {
		arguments = append(arguments, "-i", connection.Identity)
	}
	return append(arguments, "--", connection.Host)
}

func runExec(ctx context.Context, session *session, command string, streams execIO) error {
	return streams.run(ctx, "ssh", sshExecArgs(session, command)...)
}

func newShellCommand(ctx context.Context, session *session) *exec.Cmd {
	return clientCommand(ctx, "ssh", sshShellArgs(session)...)
}

func sshSessionArgs(session *session) []string {
	return []string{
		"-S", session.Platform.ControlPath,
		"-o", "ControlPersist=no",
		"-o", "ForkAfterAuthentication=no",
		"-o", "StdinNull=no",
	}
}

func sshMasterArgs(session *session) []string {
	arguments := append(sshSessionArgs(session), "-M", "-tt")
	return append(arguments, sshTargetArgs(session.Connection)...)
}

func sshDownstreamArgs(session *session, options ...string) []string {
	arguments := append(sshSessionArgs(session),
		"-o", "ControlMaster=no",
		"-o", "BatchMode=yes",
		// ControlMaster=no reuses the master, but falls back to a normal direct
		// connection when the control socket is missing or not listening. That
		// fallback would authenticate independently and bypass session
		// ownership, so ProxyCommand=false makes it fail instead.
		// RemoteCommand=none clears the configured startup command so downstream
		// channels can use their own command or shell request.
		"-o", "ProxyCommand=false",
		"-o", "RemoteCommand=none",
	)
	arguments = append(arguments, options...)
	return append(arguments, sshTargetArgs(session.Connection)...)
}

func sshExecArgs(session *session, command string) []string {
	return append(sshDownstreamArgs(session, "-T"), command)
}

func sshShellArgs(session *session) []string {
	// A script line such as ~. must reach the remote shell verbatim.
	return sshDownstreamArgs(session, "-tt", "-o", "EscapeChar=none")
}

func sshControlArgs(session *session, operation string) []string {
	arguments := append(sshSessionArgs(session),
		"-O", operation,
		"-o", "BatchMode=yes",
	)
	return append(arguments, sshTargetArgs(session.Connection)...)
}

func runControlCommand(session *session, operation string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return clientCommand(ctx, "ssh", sshControlArgs(session, operation)...).CombinedOutput()
}

func checkSession(session *session) error {
	output, err := runControlCommand(session, "check")
	if err == nil {
		return nil
	}
	message := cmp.Or(strings.TrimSpace(string(output)), err.Error())
	return &sessionUnavailableError{message: fmt.Sprintf("session %s is unavailable: %s", session.ID, message)}
}

func closeSession(session *session) error {
	output, err := runControlCommand(session, "exit")
	if err == nil {
		return nil
	}
	message := cmp.Or(strings.TrimSpace(string(output)), err.Error())
	return fmt.Errorf("session %s did not close: %s", session.ID, message)
}
