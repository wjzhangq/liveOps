package service

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const unitPath = "/etc/systemd/system/logview.service"

type Manager struct{ UnitPath string }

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
	data := fmt.Sprintf("[Unit]\nDescription=Logview read-only server\nAfter=network.target docker.service\n\n[Service]\nType=simple\nWorkingDirectory=%s\nExecStart=%s --config %s\nRestart=on-failure\nRestartSec=3\n\n[Install]\nWantedBy=multi-user.target\n", systemdEscape(workDir), systemdEscape(binary), systemdEscape(configPath))
	if err := os.WriteFile(m.path(), []byte(data), 0644); err != nil {
		return err
	}
	if err := run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := run("systemctl", "enable", "--now", "logview.service"); err != nil {
		return err
	}
	return nil
}

func (m Manager) Uninstall() error {
	_ = run("systemctl", "disable", "--now", "logview.service")
	if err := os.Remove(m.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return run("systemctl", "daemon-reload")
}

func systemdEscape(value string) string {
	return strings.NewReplacer("\\", "\\\\", " ", "\\x20", "\t", "\\x09", "\n", "\\n", "\"", "\\\"").Replace(value)
}

func run(name string, args ...string) error {
	command := exec.Command(name, args...)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return nil
}
