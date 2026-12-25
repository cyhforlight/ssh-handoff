package main

import (
	"bytes"
	"cmp"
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
			_ = runExec(ctx, session, "rm -f -- "+temporary, execIO{})
		}
	}()

	// A login script may consume stdin before running our command.
	input := io.MultiReader(strings.NewReader(tag+"\n"), source)
	stage := fmt.Sprintf(`IFS= read -r tag && [ "$tag" = %s ] && [ ! -d %s ] && cat > %s`,
		tag, destination, temporary)
	if err := runExec(context.Background(), session, stage, execIO{stdin: input, stderr: stderr}); err != nil {
		return fmt.Errorf("stage upload: %w", err)
	}

	// SSH can turn a local stdin read error into a normal remote EOF. Publish
	// only after our local read and the staging command have both succeeded.
	commit := fmt.Sprintf(`[ ! -d %s ] && mv -f -- %s %s && printf '\n%%s\n' %s`,
		destination, temporary, destination, tag)
	var receipt bytes.Buffer
	err = runExec(context.Background(), session, commit, execIO{stdout: &receipt, stderr: stderr})
	// A forced command may return success without running mv.
	if err == nil && !bytes.Contains(receipt.Bytes(), []byte("\n"+tag+"\n")) {
		err = errors.New("missing receipt")
	}
	if err != nil {
		return fmt.Errorf("upload commit unconfirmed (%w). Check destination before retrying", err)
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
	command := fmt.Sprintf(`[ -f %s ] && printf %s && cat < %s && printf %s`,
		source, tag, source, tag)
	output := &downloadWriter{tag: tag, file: temporary}
	execErr := runExec(context.Background(), session, command, execIO{stdout: output, stderr: stderr})
	// Closing stdout after a local write failure can also make cat fail.
	if err := cmp.Or(output.err, execErr); err != nil {
		return err
	}
	if err := output.finish(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, localPath)
}

// stdout must contain exactly tag + file + tag. Strip the leading tag as
// bytes arrive. The trailing one can be checked in place once SSH exits.
type downloadWriter struct {
	file     *os.File
	tag      string
	received int64
	err      error
}

func (w *downloadWriter) Write(data []byte) (int, error) {
	header := w.tag[min(w.received, transferTagSize):]
	n := min(len(header), len(data))
	if string(data[:n]) != header[:n] {
		w.err = errors.New("unexpected output before download")
		return 0, w.err
	}
	written, err := w.file.Write(data[n:])
	w.received += int64(n + written)
	w.err = err
	return n + written, err
}

func (w *downloadWriter) finish() error {
	size := w.received - 2*transferTagSize
	if size < 0 {
		return errors.New("incomplete download")
	}
	var trailer [transferTagSize]byte
	if _, err := w.file.ReadAt(trailer[:], size); err != nil {
		return err
	}
	if string(trailer[:]) != w.tag {
		return errors.New("missing download trailer or unexpected trailing output")
	}
	return w.file.Truncate(size)
}

func quotePOSIXShell(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}
