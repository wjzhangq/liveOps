package service

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const unitPath = "/etc/systemd/system/liveops.service"

var evalSymlinks = filepath.EvalSymlinks

type Manager struct {
	UnitPath  string
	Systemctl func(...string) error
}

func (m Manager) path() string {
	if m.UnitPath == "" {
		return unitPath
	}
	return m.UnitPath
}

func (m Manager) Install(binary, configPath, workDir string) error {
	if !filepath.IsAbs(binary) || !filepath.IsAbs(configPath) || !filepath.IsAbs(workDir) {
		return errors.New("binary, config, and working directory must be absolute paths")
	}
	for _, path := range []string{binary, configPath, workDir} {
		if hiddenByPrivateTmp(path) {
			return fmt.Errorf("%s is under /tmp or /var/tmp, which the service cannot see because of PrivateTmp=yes", path)
		}
		if resolved := resolveExisting(path); hiddenByPrivateTmp(resolved) {
			return fmt.Errorf("%s resolves to %s under /tmp or /var/tmp, which the service cannot see because of PrivateTmp=yes", path, resolved)
		}
	}
	data := fmt.Sprintf("[Unit]\nDescription=liveops read-only server\nAfter=network.target docker.service\n\n[Service]\nType=simple\nWorkingDirectory=%s\nExecStart=%s --config %s\nRestart=on-failure\nRestartSec=3\nNoNewPrivileges=yes\nProtectSystem=strict\nProtectHome=read-only\nPrivateTmp=yes\n\n[Install]\nWantedBy=multi-user.target\n", systemdEscape(workDir), systemdEscape(binary), systemdEscape(configPath))
	if err := os.MkdirAll(filepath.Dir(m.path()), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(m.path(), []byte(data), 0644); err != nil {
		return err
	}
	if err := m.systemctl("daemon-reload"); err != nil {
		return err
	}
	if err := m.systemctl("enable", "--now", "liveops.service"); err != nil {
		return err
	}
	return nil
}

func (m Manager) Uninstall() error {
	if err := m.systemctl("disable", "--now", "liveops.service"); err != nil {
		return err
	}
	if err := os.Remove(m.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return m.systemctl("daemon-reload")
}

func (m Manager) systemctl(args ...string) error {
	if m.Systemctl != nil {
		return m.Systemctl(args...)
	}
	return run("systemctl", args...)
}

// resolveExisting follows symlinks in the longest existing prefix of path, so a
// file that does not exist yet is still judged by where its parent points.
func resolveExisting(path string) string {
	path = filepath.Clean(path)
	rest := ""
	for {
		if resolved, err := evalSymlinks(path); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(path)
		if parent == path {
			return filepath.Join(path, rest)
		}
		rest = filepath.Join(filepath.Base(path), rest)
		path = parent
	}
}

func hiddenByPrivateTmp(path string) bool {
	path = filepath.Clean(path)
	for _, dir := range []string{"/tmp", "/var/tmp"} {
		if path == dir || strings.HasPrefix(path, dir+"/") {
			return true
		}
	}
	return false
}

func systemdEscape(value string) string {
	return strings.NewReplacer("\\", "\\\\", "%", "%%", " ", "\\x20", "\t", "\\x09", "\n", "\\n", "\"", "\\\"").Replace(value)
}

func run(name string, args ...string) error {
	command := exec.Command(name, args...)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return nil
}
