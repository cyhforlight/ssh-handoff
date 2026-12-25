package main

import (
	"bytes"
	"os"
	"testing"
)

func TestDownloadMarkersAcrossWrites(t *testing.T) {
	const tag = "ABCD1234EFGH"
	const payload = "\x00\xff" + tag
	file, err := os.CreateTemp(t.TempDir(), "download")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	writer := downloadWriter{file: file, tag: tag}
	for _, part := range []string{tag[:1], tag[1:] + payload + tag[:5], tag[5:]} {
		if n, err := writer.Write([]byte(part)); err != nil || n != len(part) {
			t.Fatalf("Write(%q) = %d, %v", part, n, err)
		}
	}
	if err := writer.finish(); err != nil {
		t.Fatal(err)
	}
	assertFileContents(t, file.Name(), []byte(payload))
}

func assertFileContents(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s contents differ: got %d bytes, want %d", path, len(got), len(want))
	}
}
