package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func copyCommand(registry *sessionRegistry, args []string, stdout, stderr io.Writer) int {
	if len(args) != 4 || (args[0] != "upload" && args[0] != "download") {
		writeTextf(stderr, "usage: %s\n", copyUsage)
		return 2
	}

	session, err := registry.resolve(args[1])
	if err != nil {
		writeTextf(stderr, "ssh-handoff copy: %v\n", err)
		return 1
	}
	if session.Mode != modeExec {
		writeTextf(stderr, "ssh-handoff copy: session %s requires exec mode\n", session.ID)
		return 1
	}

	if args[0] == "upload" {
		err = uploadFile(session, args[2], args[3], stderr)
	} else {
		err = downloadFile(session, args[2], args[3], stderr)
	}
	if err != nil {
		writeTextf(stderr, "ssh-handoff copy: %v\n", err)
		return 1
	}
	writeTextf(stdout, "copied %s via %s\n", args[0], session.ID)
	return 0
}

const transferTagSize = 12

func uploadFile(session *session, localPath, remotePath string, stderr io.Writer) (err error) {
	info, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("upload source is not a regular file: %s", localPath)
	}
	source, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()

	tag := rand.Text()[:transferTagSize]
	temporary := quotePOSIXShell(remotePath + ".ssh-handoff-" + tag)
	destination := quotePOSIXShell(remotePath)
	defer func() {
		if err != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = runTransfer(ctx, session, "rm -f -- "+temporary, nil, io.Discard, io.Discard)
		}
	}()

	// A login script may consume stdin before running our command.
	input := io.MultiReader(strings.NewReader(tag+"\n"), source)
	command := `IFS= read -r tag && [ "$tag" = ` + tag + " ] && " +
		"[ ! -d " + destination + " ] && cat > " + temporary
	if err := runTransfer(context.Background(), session, command, input, io.Discard, stderr); err != nil {
		return fmt.Errorf("stage upload: %w", err)
	}

	// SSH can turn a local stdin read error into a normal remote EOF. Publish
	// only after our local read and the staging command have both succeeded.
	command = "[ ! -d " + destination + " ] && mv -f -- " + temporary + " " + destination +
		` && printf '\n%s\n' ` + tag
	var receipt bytes.Buffer
	if err := runTransfer(context.Background(), session, command, nil, &receipt, stderr); err != nil {
		return fmt.Errorf("upload commit unconfirmed (%w). Check destination before retrying", err)
	}
	// A forced command may return success without running mv.
	if !bytes.Contains(receipt.Bytes(), []byte("\n"+tag+"\n")) {
		return errors.New("upload commit unconfirmed. Check destination before retrying")
	}
	return nil
}

func downloadFile(session *session, remotePath, localPath string, stderr io.Writer) error {
	temporary, err := os.CreateTemp(filepath.Dir(localPath), ".ssh-handoff-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer func() {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
	}()

	source := quotePOSIXShell(remotePath)
	tag := rand.Text()[:transferTagSize]
	command := "[ -f " + source + " ] && printf " + tag + " && cat < " + source + " && printf " + tag
	output := &downloadWriter{header: tag, file: temporary}
	err = runTransfer(context.Background(), session, command, nil, output, stderr)
	// Closing stdout after a local write failure can also make cat fail.
	if output.err != nil {
		return output.err
	}
	if err != nil {
		return err
	}
	if err := output.finish(tag); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, localPath)
}

// Strip the header as it arrives, then verify and remove the trailer in
// the temporary file. A login banner or logout message must not become
// file content, even if the remote shell reports success.
type downloadWriter struct {
	header string
	file   *os.File
	err    error
}

func (output *downloadWriter) Write(data []byte) (int, error) {
	n := min(len(output.header), len(data))
	if string(data[:n]) != output.header[:n] {
		output.err = errors.New("unexpected output before download")
		return 0, output.err
	}
	output.header = output.header[n:]
	written, err := output.file.Write(data[n:])
	output.err = err
	return n + written, err
}

func (output *downloadWriter) finish(tag string) error {
	if output.header != "" {
		return errors.New("missing download header")
	}
	var trailer [transferTagSize]byte
	size, err := output.file.Seek(-transferTagSize, io.SeekEnd)
	if err != nil {
		return err
	}
	if _, err := io.ReadFull(output.file, trailer[:]); err != nil {
		return err
	}
	if string(trailer[:]) != tag {
		return errors.New("missing download trailer or unexpected trailing output")
	}
	return output.file.Truncate(size)
}

type readerOnly struct{ io.Reader }
type writerOnly struct{ io.Writer }

func runTransfer(ctx context.Context, session *session, command string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd, cleanup, err := newSessionCommand(ctx, session, command)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}
	// Keep file I/O in Go: passing *os.File directly lets the SSH client hide
	// read/write failures behind the remote command's successful exit status.
	if stdin != nil {
		cmd.Stdin = readerOnly{stdin}
	}
	cmd.Stdout, cmd.Stderr = writerOnly{stdout}, writerOnly{stderr}
	return cmd.Run()
}

func quotePOSIXShell(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}
