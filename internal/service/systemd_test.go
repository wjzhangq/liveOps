package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallWritesUnitAndPreservesConfig(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "logview.service")
	manager := Manager{UnitPath: unit}
	config := filepath.Join(t.TempDir(), "config file.yaml")
	if err := os.WriteFile(config, []byte("port: 8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := manager.Install("/usr/local/bin/logview", config, "/opt/logview"); err == nil {
		t.Fatal("expected systemctl to fail in test environment")
	}
	data, err := os.ReadFile(unit)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "WorkingDirectory=/opt/logview") || !strings.Contains(string(data), "config\\x20file.yaml") {
		t.Fatalf("unexpected unit: %s", data)
	}
	if _, err := os.Stat(config); err != nil {
		t.Fatalf("config should be preserved: %v", err)
	}
}

func TestUninstallRemovesUnitAndPreservesConfig(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "logview.service")
	config := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(unit, []byte("unit"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("port: 8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := (Manager{UnitPath: unit}).Uninstall(); err == nil {
		t.Fatal("expected systemctl to fail in test environment")
	}
	if _, err := os.Stat(unit); !os.IsNotExist(err) {
		t.Fatalf("unit still exists: %v", err)
	}
	if _, err := os.Stat(config); err != nil {
		t.Fatalf("config should be preserved: %v", err)
	}
}

func TestInstallRequiresAbsolutePaths(t *testing.T) {
	if err := (Manager{UnitPath: filepath.Join(t.TempDir(), "unit")}).Install("relative", "/etc/logview/config.yaml", "/"); err == nil {
		t.Fatal("expected relative path rejection")
	}
}
