package main

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"sync"
	"unicode/utf8"
)

type runStatus struct {
	Session  string        `json:"session"`
	Mode     executionMode `json:"mode"`
	ExitCode *int          `json:"exit_code"`
	TimedOut bool          `json:"timed_out"`
	Warning  string        `json:"warning,omitzero"`
}

type commandError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorResponse struct {
	Error commandError `json:"error"`
}

type execResult struct {
	runStatus
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}

type shellResult struct {
	runStatus
	Output string `json:"output"`
}

type runOutput interface {
	commandOutput
	writeResult(runStatus) error
	writeError(string, error) error
}

func newRunOutput(writer io.Writer, streaming bool) runOutput {
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	if streaming {
		return &ndjsonOutput{encoder: encoder}
	}
	encoder.SetIndent("", "  ")
	return &bufferedOutput{encoder: encoder}
}

type bufferedOutput struct {
	encoder        *json.Encoder
	stdout, stderr bytes.Buffer
}

func (o *bufferedOutput) execWriters() (stdout, stderr io.Writer) {
	return &o.stdout, &o.stderr
}

func (o *bufferedOutput) shellWriter() io.Writer { return &o.stdout }
func (*bufferedOutput) failure() error           { return nil }

func (o *bufferedOutput) writeResult(status runStatus) error {
	if status.Mode == modeExec {
		return o.encoder.Encode(execResult{runStatus: status, Stdout: o.stdout.String(), Stderr: o.stderr.String()})
	}
	return o.encoder.Encode(shellResult{runStatus: status, Output: o.stdout.String()})
}

func (o *bufferedOutput) writeError(code string, cause error) error {
	response := commandError{Code: code, Message: cause.Error()}
	return o.encoder.Encode(errorResponse{Error: response})
}

type outputEvent struct {
	Type string `json:"type"`
	Data string `json:"data"`
}

type resultEvent struct {
	Type string `json:"type"`
	runStatus
}

type errorEvent struct {
	Type  string       `json:"type"`
	Error commandError `json:"error"`
}

type ndjsonOutput struct {
	encoder *json.Encoder
	writers []*streamWriter
	mu      sync.Mutex
	err     error
}

func (o *ndjsonOutput) execWriters() (stdout, stderr io.Writer) {
	return o.writer("stdout"), o.writer("stderr")
}

func (o *ndjsonOutput) shellWriter() io.Writer { return o.writer("output") }

func (o *ndjsonOutput) writer(stream string) io.Writer {
	writer := &streamWriter{output: o, stream: stream}
	o.writers = append(o.writers, writer)
	return writer
}

func (o *ndjsonOutput) failure() error { return o.err }

type streamWriter struct {
	output *ndjsonOutput
	stream string
	carry  []byte
}

func (w *streamWriter) Write(data []byte) (int, error) {
	o := w.output
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.err != nil {
		return 0, o.err
	}
	size := len(data)
	if len(w.carry) > 0 {
		data = slices.Concat(w.carry, data)
	}
	n := completeUTF8Prefix(data)
	w.carry = bytes.Clone(data[n:])
	if n == 0 {
		return size, nil
	}
	if err := o.encoder.Encode(outputEvent{Type: w.stream, Data: string(data[:n])}); err != nil {
		o.err = err
		return 0, err
	}
	return size, nil
}

func (o *ndjsonOutput) writeResult(status runStatus) error {
	return o.finish(resultEvent{Type: "result", runStatus: status})
}

func (o *ndjsonOutput) writeError(code string, cause error) error {
	response := commandError{Code: code, Message: cause.Error()}
	return o.finish(errorEvent{Type: "error", Error: response})
}

func (o *ndjsonOutput) finish(event any) error {
	for _, writer := range o.writers {
		tail := writer.carry
		if len(tail) == 0 {
			continue
		}
		if err := o.encoder.Encode(outputEvent{Type: writer.stream, Data: string(tail)}); err != nil {
			return err
		}
	}
	return o.encoder.Encode(event)
}

func completeUTF8Prefix(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	start := len(data) - 1
	for start > 0 && !utf8.RuneStart(data[start]) {
		start--
	}
	if utf8.FullRune(data[start:]) {
		return len(data)
	}
	return start
}
