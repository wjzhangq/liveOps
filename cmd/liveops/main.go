package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var docker *dockersource.Client
	if cfg.Log.DockerLog {
		docker = dockersource.New(defaultDockerSocket())
	}
	collector := gpu.NewCollector(gpu.ExecRunner{}, time.Second)
	if cfg.GPU {
		collector.Start(ctx)
	}
	address := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	log.Printf("liveops listening on %s", address)
	err = serve(ctx, newHTTPServer(ctx, address, httpserver.New(cfg, docker, collector).Handler()), listener)
	if err == nil {
		log.Print("liveops stopped")
	}
	return err
}

const shutdownTimeout = 5 * time.Second

// Request contexts derive from ctx so open SSE streams end on shutdown;
// Shutdown alone waits for them indefinitely.
func newHTTPServer(ctx context.Context, address string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              address,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
}

func serve(ctx context.Context, server *http.Server, listener net.Listener) error {
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		_ = server.Close()
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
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
