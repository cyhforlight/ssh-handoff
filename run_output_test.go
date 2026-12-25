package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestStreamingOutputKeepsUTF8PerStream(t *testing.T) {
	for _, terminal := range []string{"result", "error"} {
		t.Run(terminal, func(t *testing.T) {
			var buf bytes.Buffer
			out := newRunOutput(&buf, true)
			for _, part := range []outputEvent{
				{streamStdout, "\xe4\xb8"}, {streamStderr, "\xc3"},
				{streamStdout, "\xad"}, {streamStderr, "\xa9\xe2"},
			} {
				if err := out.emit(part.Type, []byte(part.Data)); err != nil {
					t.Fatal(err)
				}
			}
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
			wantEvent(outputEvent{streamStdout, "中"})
			wantEvent(outputEvent{streamStderr, "é"})

			var err error
			if terminal == "error" {
				err = out.writeError("execution_error", errors.New("failed"))
			} else {
				err = out.writeResult(runStatus{Session: "ABCD", Mode: modeExec, ExitCode: new(0)})
			}
			if err != nil {
				t.Fatal(err)
			}
			wantEvent(outputEvent{streamStderr, "\uFFFD"})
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
