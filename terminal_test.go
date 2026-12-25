package main

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestTerminalOutputFailureDrainsUntilShutdown(t *testing.T) {
	reader, stdout := io.Pipe()
	_ = reader.Close()
	terminal := bytes.NewReader(make([]byte, 1<<20))
	stops := 0
	err := <-relayTerminalOutput(stdout, terminal, func() { stops++ })
	if !errors.Is(err, io.ErrClosedPipe) || stops != 1 || terminal.Len() != 0 {
		t.Fatalf("relay error = %v, terminations = %d, unread bytes = %d", err, stops, terminal.Len())
	}
}
