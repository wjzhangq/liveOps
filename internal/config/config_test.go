package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaults(t *testing.T) {
	cfg := Defaults()
	if cfg.Host != "0.0.0.0" || cfg.Port != 8080 || cfg.LastLog != 100 || !cfg.GPU || !cfg.Log.DockerLog || len(cfg.Log.Files) != 0 {
		t.Fatalf("unexpected defaults: %#v", cfg)
	}
}
func TestLoadMissingUsesDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil || cfg.Port != 8080 {
		t.Fatalf("Load() = %#v, %v", cfg, err)
	}
}
func TestLoadPartialConfigKeepsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("port: 9090\nlog:\n  files:\n    access: /var/log/access.log\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 9090 || cfg.Host != "0.0.0.0" || !cfg.GPU || !cfg.Log.DockerLog || cfg.Log.Files["access"] != "/var/log/access.log" {
		t.Fatalf("defaults not preserved: %#v", cfg)
	}
}
func TestValidateRejectsUnsafeConfig(t *testing.T) {
	cfg := Defaults()
	cfg.Log.Files["relative"] = "var/log/app.log"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected relative path to be rejected")
	}
}
func TestLoadRejectsUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("unknown: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected unknown field error")
	}
}
func TestLoadRejectsMultipleDocuments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("port: 8080\n---\nport: 9090\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected multiple YAML documents rejection")
	}
}
func TestLoadRejectsDuplicateFileAlias(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "log:\n  app: /var/log/a.log\n  files:\n    app: /var/log/b.log\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		_, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), `"app"`) || !strings.Contains(err.Error(), "duplicate") {
			t.Fatalf("Load() error = %v, want duplicate alias error naming app", err)
		}
	}
}
func TestLoadMapsFlatLogKeysToFileAliases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("port: 8080\nlog:\n  file1: /var/log/nginx/access.log\n  docker_log: false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Log.Files["file1"] != "/var/log/nginx/access.log" || cfg.Log.DockerLog {
		t.Fatalf("unexpected log config: %#v", cfg.Log)
	}
}
