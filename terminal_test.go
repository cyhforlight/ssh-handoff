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

func TestHandoffWithinAndAcrossReads(t *testing.T) {
	var remote bytes.Buffer
	controller := handoffController{remote: &remote}
	for _, step := range []struct {
		input, want      string
		changed, managed bool
	}{
		{"a\x1dhidden\x1db", "a" + noopCommand + noopCommand + "b", true, false},
		{"\x1d", noopCommand, true, true},
		{"hidden", "", false, true},
		{"hidden\x1dc", noopCommand + "c", true, false},
	} {
		remote.Reset()
		changed, err := controller.handleInput([]byte(step.input))
		if err != nil || changed != step.changed || controller.managed() != step.managed || remote.String() != step.want {
			t.Errorf("input %q: remote = %q, changed = %t, managed = %t, err = %v", step.input, remote.String(), changed, controller.managed(), err)
		}
	}
}
