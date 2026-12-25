package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"testing"
)

func TestStreamingOutputKeepsUTF8PerStream(t *testing.T) {
	for _, terminal := range []string{"result", "error"} {
		t.Run(terminal, func(t *testing.T) {
			var buf bytes.Buffer
			out := newRunOutput(&buf, true)
			stdout, stderr := out.execWriters()
			write := func(w io.Writer, data string) {
				t.Helper()
				if _, err := io.WriteString(w, data); err != nil {
					t.Fatal(err)
				}
			}
			write(stdout, "\xe4\xb8")
			write(stderr, "\xc3")
			write(stdout, "\xad")
			write(stderr, "\xa9\xe2")

			wantEvent := func(want outputEvent) {
				t.Helper()
				line, err := buf.ReadBytes('\n')
				if err != nil {
					t.Fatalf("missing %v: %v", want, err)
				}
				var event outputEvent
				if err := json.Unmarshal(line, &event); err != nil || event != want {
					t.Fatalf("event = %q, %v, want %+v", line, err, want)
				}
			}
			wantEvent(outputEvent{"stdout", "中"})
			wantEvent(outputEvent{"stderr", "é"})

			var err error
			if terminal == "error" {
				err = out.writeError("execution_error", errors.New("failed"))
			} else {
				err = out.writeResult(runStatus{Session: "ABCD", Mode: modeExec, ExitCode: new(0)})
			}
			if err != nil {
				t.Fatal(err)
			}
			wantEvent(outputEvent{"stderr", "\uFFFD"})
			var last map[string]any
			if err := json.Unmarshal(buf.Bytes(), &last); err != nil || last["type"] != terminal {
				t.Fatalf("unexpected terminal event %q: %v", buf.String(), err)
			}
			for _, field := range []string{"stdout", "stderr", "output"} {
				if _, ok := last[field]; ok {
					t.Errorf("terminal event repeated %s", field)
				}
			}
		})
	}
}
