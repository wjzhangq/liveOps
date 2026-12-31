package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallWritesUnitAndPreservesConfig(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "etc", "logview.service")
	config := filepath.Join(t.TempDir(), "config file.yaml")
	if err := os.WriteFile(config, []byte("port: 8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	manager := Manager{UnitPath: unit, Systemctl: func(args ...string) error { calls++; return nil }}
	if err := manager.Install("/usr/local/bin/logview", config, "/opt/logview"); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("systemctl calls = %d", calls)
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

func TestInstallDoesNotEnableWhenDaemonReloadFails(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "logview.service")
	calls := 0
	manager := Manager{UnitPath: unit, Systemctl: func(...string) error { calls++; return errors.New("daemon reload failed") }}
	if err := manager.Install("/usr/local/bin/logview", "/etc/logview.yaml", "/opt/logview"); err == nil {
		t.Fatal("expected error")
	}
	if calls != 1 {
		t.Fatalf("expected one systemctl call, got %d", calls)
	}
}

func TestUninstallPreservesUnitWhenDisableFails(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "logview.service")
	config := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(unit, []byte("unit"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("port: 8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	manager := Manager{UnitPath: unit, Systemctl: func(...string) error { return errors.New("disable failed") }}
	if err := manager.Uninstall(); err == nil {
		t.Fatal("expected systemctl error")
	}
	if _, err := os.Stat(unit); err != nil {
		t.Fatalf("unit should remain after disable failure: %v", err)
	}
	if _, err := os.Stat(config); err != nil {
		t.Fatalf("config should be preserved: %v", err)
	}
}

func TestUninstallRemovesUnitAfterSuccessfulDisable(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "logview.service")
	if err := os.WriteFile(unit, []byte("unit"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	manager := Manager{UnitPath: unit, Systemctl: func(...string) error { calls++; return nil }}
	if err := manager.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("systemctl calls = %d", calls)
	}
	if _, err := os.Stat(unit); !os.IsNotExist(err) {
		t.Fatalf("unit still exists: %v", err)
	}
}

func TestInstallRequiresAbsolutePaths(t *testing.T) {
	if err := (Manager{UnitPath: filepath.Join(t.TempDir(), "unit")}).Install("relative", "/etc/logview/config.yaml", "/"); err == nil {
		t.Fatal("expected relative path rejection")
	}
}
