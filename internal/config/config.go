package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config defines the server's supported log sources and collection options.
type Config struct {
	Host    string    `yaml:"host"`
	Port    int       `yaml:"port"`
	LastLog int       `yaml:"last_log"`
	Log     LogConfig `yaml:"log"`
	GPU     bool      `yaml:"gpu"`
}

type LogConfig struct {
	Files     map[string]string `yaml:"files"`
	DockerLog bool              `yaml:"docker_log"`
}

func Defaults() Config {
	return Config{Host: "0.0.0.0", Port: 8080, LastLog: 100, GPU: true, Log: LogConfig{Files: map[string]string{}, DockerLog: true}}
}

func Load(path string) (Config, error) {
	cfg := Defaults()
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return Config{}, fmt.Errorf("open config: %w", err)
	}
	defer file.Close()
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode config: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return Config{}, errors.New("config must contain one YAML document")
		}
		return Config{}, fmt.Errorf("decode config: %w", err)
	}
	if cfg.Log.Files == nil {
		cfg.Log.Files = map[string]string{}
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.Host) == "" {
		return errors.New("host must not be empty")
	}
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	if c.LastLog < 1 || c.LastLog > 10000 {
		return errors.New("last_log must be between 1 and 10000")
	}
	for alias, path := range c.Log.Files {
		if strings.TrimSpace(alias) == "" || strings.ContainsAny(alias, "\r\n") {
			return errors.New("file log aliases must be non-empty single-line names")
		}
		if !filepath.IsAbs(path) {
			return fmt.Errorf("file log %q path must be absolute", alias)
		}
	}
	return nil
}
