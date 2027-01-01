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

func TestDockerSocketFromHost(t *testing.T) {
	tests := []struct {
		host string
		want string
	}{
		{"", "/var/run/docker.sock"},
		{"unix:///run/user/1000/docker.sock", "/run/user/1000/docker.sock"},
		{"unix:///d.sock", "/d.sock"},
		{"unix://", "/var/run/docker.sock"},
		{"tcp://127.0.0.1:2375", "/var/run/docker.sock"},
		{"/run/docker.sock", "/var/run/docker.sock"},
	}
	for _, test := range tests {
		if got := dockerSocketFromHost(test.host); got != test.want {
			t.Errorf("dockerSocketFromHost(%q) = %q, want %q", test.host, got, test.want)
		}
	}
}
