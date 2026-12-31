package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"liveops/internal/config"
	"liveops/internal/dockersource"
	"liveops/internal/gpu"
	"liveops/internal/httpserver"
	"liveops/internal/service"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

var stdout io.Writer = os.Stdout

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "install":
			return install(args[1:])
		case "uninstall":
			return (service.Manager{}).Uninstall()
		}
	}
	flags := flag.NewFlagSet("liveops", flag.ContinueOnError)
	configPath := flags.String("config", "config.yaml", "path to YAML configuration")
	showVersion := flags.Bool("version", false, "print version and exit")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		_, err := fmt.Fprintf(stdout, "liveops %s\n", version)
		return err
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	var docker *dockersource.Client
	if cfg.Log.DockerLog {
		docker = dockersource.New(defaultDockerSocket())
	}
	collector := gpu.NewCollector(gpu.ExecRunner{}, time.Second)
	if cfg.GPU {
		collector.Start(context.Background())
	}
	server := httpserver.New(cfg, docker, collector)
	address := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	log.Printf("liveops listening on %s", address)
	return http.ListenAndServe(address, server.Handler())
}

func install(args []string) error {
	flags := flag.NewFlagSet("install", flag.ContinueOnError)
	configPath := flags.String("config", "config.yaml", "path to YAML configuration")
	if err := flags.Parse(args); err != nil {
		return err
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	binary, err = filepath.Abs(binary)
	if err != nil {
		return err
	}
	workDir, err := os.Getwd()
	if err != nil {
		return err
	}
	path, err := filepath.Abs(*configPath)
	if err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		if _, err := exec.LookPath("sudo"); err != nil {
			return errors.New("install requires root privileges or sudo")
		}
		return exec.Command("sudo", append([]string{binary, "install", "--config", path}, flags.Args()...)...).Run()
	}
	return (service.Manager{}).Install(binary, path, workDir)
}

func defaultDockerSocket() string {
	return dockerSocketFromHost(os.Getenv("DOCKER_HOST"))
}

// dockerSocketFromHost only honors unix:// hosts; the client cannot dial TCP or SSH endpoints.
func dockerSocketFromHost(host string) string {
	if path, ok := strings.CutPrefix(host, "unix://"); ok && path != "" {
		return path
	}
	return "/var/run/docker.sock"
}
