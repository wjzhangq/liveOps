package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunVersionPrintsInjectedVersion(t *testing.T) {
	oldVersion, oldStdout := version, stdout
	t.Cleanup(func() { version, stdout = oldVersion, oldStdout })
	version = "v9.8.7"
	var out bytes.Buffer
	stdout = &out

	if err := run([]string{"--version", "--config", t.TempDir() + "/missing.yaml"}); err != nil {
		t.Fatalf("run --version: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "liveops v9.8.7" {
		t.Fatalf("output = %q, want %q", got, "liveops v9.8.7")
	}
}
