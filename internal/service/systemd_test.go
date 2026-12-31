package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallWritesUnit(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "etc", "liveops.service")
	config := "/etc/liveops/config file.yaml"
	calls := 0
	manager := Manager{UnitPath: unit, Systemctl: func(args ...string) error { calls++; return nil }}
	if err := manager.Install("/usr/local/bin/liveops", config, "/opt/liveops"); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("systemctl calls = %d", calls)
	}
	data, err := os.ReadFile(unit)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "WorkingDirectory=/opt/liveops") || !strings.Contains(string(data), "config\\x20file.yaml") {
		t.Fatalf("unexpected unit: %s", data)
	}
	for _, want := range []string{"\nNoNewPrivileges=yes\n", "\nProtectSystem=strict\n", "\nProtectHome=read-only\n", "\nPrivateTmp=yes\n"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("unit missing %q:\n%s", strings.TrimSpace(want), data)
		}
	}
	if strings.Contains(string(data), "User=") {
		t.Fatalf("unit should keep running as root:\n%s", data)
	}
}

func TestInstallEscapesSpecifiers(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "liveops.service")
	manager := Manager{UnitPath: unit, Systemctl: func(...string) error { return nil }}
	if err := manager.Install("/opt/100%/liveops", "/opt/100%/config.yaml", "/opt/100%h"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(unit)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"WorkingDirectory=/opt/100%%h\n", "ExecStart=/opt/100%%/liveops --config /opt/100%%/config.yaml\n"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("unit missing %q:\n%s", want, data)
		}
	}
}

func TestInstallDoesNotEnableWhenDaemonReloadFails(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "liveops.service")
	calls := 0
	manager := Manager{UnitPath: unit, Systemctl: func(...string) error { calls++; return errors.New("daemon reload failed") }}
	if err := manager.Install("/usr/local/bin/liveops", "/etc/liveops.yaml", "/opt/liveops"); err == nil {
		t.Fatal("expected error")
	}
	if calls != 1 {
		t.Fatalf("expected one systemctl call, got %d", calls)
	}
}

func TestUninstallPreservesUnitWhenDisableFails(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "liveops.service")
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
	unit := filepath.Join(t.TempDir(), "liveops.service")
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

func TestInstallRejectsPathsHiddenByPrivateTmp(t *testing.T) {
	for _, paths := range [][3]string{
		{"/tmp/liveops", "/opt/liveops/config.yaml", "/opt/liveops"},
		{"/opt/liveops/liveops", "/var/tmp/x/config.yaml", "/opt/liveops"},
		{"/opt/liveops/liveops", "/opt/liveops/config.yaml", "/tmp"},
		{"/opt/liveops/liveops", "/opt/../tmp/config.yaml", "/opt/liveops"},
	} {
		unit := filepath.Join(t.TempDir(), "liveops.service")
		calls := 0
		manager := Manager{UnitPath: unit, Systemctl: func(...string) error { calls++; return nil }}
		if err := manager.Install(paths[0], paths[1], paths[2]); err == nil || !strings.Contains(err.Error(), "PrivateTmp") {
			t.Fatalf("Install(%q) error = %v", paths, err)
		}
		if _, err := os.Stat(unit); !os.IsNotExist(err) || calls != 0 {
			t.Fatalf("Install(%q) wrote unit or called systemctl: %v, %d", paths, err, calls)
		}
	}
	unit := filepath.Join(t.TempDir(), "liveops.service")
	if err := (Manager{UnitPath: unit, Systemctl: func(...string) error { return nil }}).Install("/opt/tmpdata/liveops", "/srv/tmp/config.yaml", "/opt/tmpdata"); err != nil {
		t.Fatalf("paths merely containing tmp should be accepted: %v", err)
	}
}

func TestInstallRejectsSymlinkIntoPrivateTmp(t *testing.T) {
	previous := evalSymlinks
	t.Cleanup(func() { evalSymlinks = previous })
	evalSymlinks = func(path string) (string, error) {
		if path == "/opt/liveops/config.yaml" {
			return "/tmp/real/config.yaml", nil
		}
		return "", os.ErrNotExist
	}
	unit := filepath.Join(t.TempDir(), "liveops.service")
	err := (Manager{UnitPath: unit, Systemctl: func(...string) error { return nil }}).Install("/opt/liveops/liveops", "/opt/liveops/config.yaml", "/opt/liveops")
	if err == nil || !strings.Contains(err.Error(), "/tmp/real/config.yaml") {
		t.Fatalf("Install error = %v", err)
	}
	if _, err := os.Stat(unit); !os.IsNotExist(err) {
		t.Fatalf("unit written: %v", err)
	}
}

func TestInstallRejectsMissingFileUnderSymlinkIntoPrivateTmp(t *testing.T) {
	previous := evalSymlinks
	t.Cleanup(func() { evalSymlinks = previous })
	evalSymlinks = func(path string) (string, error) {
		if path == "/opt/link" {
			return "/var/tmp/real", nil
		}
		return "", os.ErrNotExist
	}
	unit := filepath.Join(t.TempDir(), "liveops.service")
	err := (Manager{UnitPath: unit, Systemctl: func(...string) error { return nil }}).Install("/opt/liveops/liveops", "/opt/link/sub/config.yaml", "/opt/liveops")
	if err == nil || !strings.Contains(err.Error(), "/var/tmp/real/sub/config.yaml") {
		t.Fatalf("Install error = %v", err)
	}
}

func TestInstallRequiresAbsolutePaths(t *testing.T) {
	if err := (Manager{UnitPath: filepath.Join(t.TempDir(), "unit")}).Install("relative", "/etc/liveops/config.yaml", "/"); err == nil {
		t.Fatal("expected relative path rejection")
	}
}
