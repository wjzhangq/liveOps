package httpserver

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"liveops/internal/config"
	"liveops/internal/gpu"
	"liveops/internal/logsource"
	"net/http"
	"strings"
	"time"
)

//go:embed web/*
var webFiles embed.FS

type DockerClient interface {
	Running(context.Context) ([]logsource.Container, error)
	Follow(context.Context, string) (io.ReadCloser, error)
	Tail(context.Context, string, int) (io.ReadCloser, error)
}
type Server struct {
	config config.Config
	gpu    *gpu.Collector
	logs   logsource.Catalog
	mux    *http.ServeMux
}

func New(cfg config.Config, docker DockerClient, collector *gpu.Collector) *Server {
	s := &Server{config: cfg, gpu: collector, logs: logsource.Catalog{Files: cfg.Log.Files, Docker: docker}, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /api/config", s.handleConfig)
	s.mux.HandleFunc("GET /api/sources", s.handleSources)
	s.mux.HandleFunc("GET /api/logs/tail", s.handleTail)
	s.mux.HandleFunc("GET /api/logs/stream", s.handleStream)
	s.mux.HandleFunc("GET /api/gpu", s.handleGPU)
	s.mux.Handle("/", http.FileServer(http.FS(webFiles)))
	return s
}
func (s *Server) Handler() http.Handler { return s.mux }
func (s *Server) handleConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{"last_log": s.config.LastLog, "docker_log": s.config.Log.DockerLog, "gpu": s.config.GPU})
}
func (s *Server) handleSources(w http.ResponseWriter, r *http.Request) {
	sources, err := s.logs.List(r.Context(), s.config.Log.DockerLog)
	if err != nil && len(sources) == 0 {
		writeJSONError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, map[string]any{"sources": sources, "warning": errorString(err)})
}
func (s *Server) handleTail(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("source") == "" {
		writeJSONError(w, http.StatusBadRequest, "source is required")
		return
	}
	source, err := s.logs.Resolve(r.Context(), r.URL.Query().Get("source"), s.config.Log.DockerLog)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	if source.Kind != "file" && source.Kind != "docker" {
		writeJSONError(w, http.StatusNotFound, "unknown log source")
		return
	}
	lines := []string{}
	if source.Kind == "file" {
		lines, err = logsource.TailFile(source.Path, s.config.LastLog)
	} else if s.logs.Docker != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		reader, openErr := s.logs.Docker.Tail(ctx, strings.TrimPrefix(source.ID, "docker:"), s.config.LastLog)
		if openErr != nil {
			err = openErr
		} else {
			lines, err = readLines(reader, s.config.LastLog)
			_ = reader.Close()
		}
	}
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, map[string]any{"lines": lines})
}
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("source") == "" {
		writeJSONError(w, http.StatusBadRequest, "source is required")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming is unavailable")
		return
	}
	source, err := s.logs.Resolve(r.Context(), r.URL.Query().Get("source"), s.config.Log.DockerLog)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	if source.Kind != "file" && source.Kind != "docker" {
		writeJSONError(w, http.StatusNotFound, "unknown log source")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	ctx := r.Context()
	lines := make(chan string, 128)
	errorsCh := make(chan error, 1)
	go func() {
		var followErr error
		if source.Kind == "file" {
			followErr = logsource.FollowFileFromEnd(ctx, source.Path, 200*time.Millisecond, func(line string) error { return pushLine(ctx, lines, line) })
		} else if s.logs.Docker != nil {
			var reader io.ReadCloser
			reader, followErr = s.logs.Docker.Follow(ctx, strings.TrimPrefix(source.ID, "docker:"))
			if followErr == nil {
				followErr = scanStream(ctx, reader, lines)
				_ = reader.Close()
			}
		} else {
			followErr = errors.New("Docker is unavailable")
		}
		select {
		case errorsCh <- followErr:
		default:
		}
	}()
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()
	for {
		select {
		case <-ctx.Done():
			return
		case line := <-lines:
			payload, _ := json.Marshal(map[string]string{"line": line})
			if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
				return
			}
			flusher.Flush()
		case followErr := <-errorsCh:
			if followErr != nil && !errors.Is(followErr, context.Canceled) {
				payload, _ := json.Marshal(map[string]string{"error": followErr.Error()})
				_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", payload)
				flusher.Flush()
			}
			return
		}
	}
}
func (s *Server) handleGPU(w http.ResponseWriter, _ *http.Request) {
	if !s.config.GPU {
		writeJSONError(w, http.StatusNotFound, "GPU monitoring is disabled")
		return
	}
	if s.gpu == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "GPU collector is unavailable")
		return
	}
	writeJSON(w, s.gpu.Latest())
}
func scanStream(ctx context.Context, reader io.Reader, lines chan<- string) error {
	buffer := make([]byte, 32*1024)
	pending := ""
	for {
		n, err := reader.Read(buffer)
		pending += string(buffer[:n])
		for {
			index := strings.IndexByte(pending, '\n')
			if index < 0 {
				break
			}
			line := strings.TrimSuffix(pending[:index], "\r")
			pending = pending[index+1:]
			if pushErr := pushLine(ctx, lines, line); pushErr != nil {
				return pushErr
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if pending != "" {
					return pushLine(ctx, lines, pending)
				}
				return nil
			}
			return err
		}
	}
}
func pushLine(ctx context.Context, lines chan<- string, line string) error {
	select {
	case lines <- line:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func readLines(reader io.Reader, limit int) ([]string, error) {
	buffer := make([]byte, 32*1024)
	pending := ""
	lines := logsource.NewRing(limit)
	for {
		n, err := reader.Read(buffer)
		pending += string(buffer[:n])
		for {
			index := strings.IndexByte(pending, '\n')
			if index < 0 {
				break
			}
			lines.Add(strings.TrimSuffix(pending[:index], "\r"))
			pending = pending[index+1:]
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if pending != "" {
					lines.Add(pending)
				}
				return lines.Snapshot(), nil
			}
			return nil, err
		}
	}
}
func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
func writeJSONError(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	writeJSON(w, map[string]string{"error": message})
}
func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
