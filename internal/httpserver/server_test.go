package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"liveops/internal/config"
	"liveops/internal/gpu"
	"liveops/internal/logsource"
)

type fakeDocker struct {
	containers []logsource.Container
	tail       string
	follow     string
}

func (f fakeDocker) Running(context.Context) ([]logsource.Container, error) { return f.containers, nil }
func (f fakeDocker) Tail(context.Context, string, int) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(f.tail)), nil
}
func (f fakeDocker) Follow(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(f.follow)), nil
}

func TestHandleTailOnlyResolvesConfiguredFile(t *testing.T) {
	server := New(config.Defaults(), nil, nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/api/logs/tail?source=file:unknown", nil))
	if response.Code != 404 {
		t.Fatalf("got status %d", response.Code)
	}
}
func TestHandleTailRequiresSource(t *testing.T) {
	server := New(config.Defaults(), nil, nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/api/logs/tail", nil))
	if response.Code != 400 {
		t.Fatalf("got status %d", response.Code)
	}
}
func TestJSONErrorSetsContentType(t *testing.T) {
	server := New(config.Defaults(), nil, nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/api/logs/tail?source=file:unknown", nil))
	if got := response.Result().Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("got Content-Type %q", got)
	}
	if !strings.Contains(response.Body.String(), `"error"`) {
		t.Fatalf("unexpected body: %s", response.Body.String())
	}
}
func TestHandleConfigReportsFeatureFlags(t *testing.T) {
	cfg := config.Defaults()
	cfg.GPU = false
	server := New(cfg, nil, nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/api/config", nil))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"gpu":false`) {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
}
func TestDockerTailUsesBoundedNonFollowingRequest(t *testing.T) {
	cfg := config.Defaults()
	cfg.LastLog = 2
	server := New(cfg, fakeDocker{containers: []logsource.Container{{ID: "abc", Name: "web"}}, tail: "one\ntwo\nthree\n"}, nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/api/logs/tail?source=docker:abc", nil))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"two"`) || !strings.Contains(response.Body.String(), `"three"`) || strings.Contains(response.Body.String(), `"one"`) {
		t.Fatalf("unexpected tail: %d %s", response.Code, response.Body.String())
	}
}
func TestHandleGPUDisabledDoesNotDereferenceCollector(t *testing.T) {
	cfg := config.Defaults()
	cfg.GPU = false
	server := New(cfg, nil, nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/api/gpu", nil))
	if response.Code != 404 {
		t.Fatalf("got status %d", response.Code)
	}
}
func TestHandleGPUReportsMissingCollector(t *testing.T) {
	server := New(config.Defaults(), nil, nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/api/gpu", nil))
	if response.Code != 503 {
		t.Fatalf("got status %d", response.Code)
	}
}
func TestHandleGPUReturnsSharedSnapshot(t *testing.T) {
	collector := gpu.NewCollector(nil, 0)
	collector.Collect(context.Background())
	server := New(config.Defaults(), nil, collector)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/api/gpu", nil))
	if response.Code != 200 || !strings.Contains(response.Body.String(), "updated_at") {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
}
func TestFileTailThenStreamDoesNotReplayExistingLines(t *testing.T) {
	path := t.TempDir() + "/app.log"
	if err := os.WriteFile(path, []byte("existing\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Log.Files = map[string]string{"app": path}
	server := New(cfg, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest("GET", "/api/logs/stream?source=file:app", nil).WithContext(ctx)
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { server.Handler().ServeHTTP(response, request); close(done) }()
	time.Sleep(30 * time.Millisecond)
	if err := os.WriteFile(path, []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	cancel()
	<-done
	if strings.Count(response.Body.String(), `"line":"new"`) != 1 || strings.Contains(response.Body.String(), `"line":"existing"`) {
		t.Fatalf("unexpected stream replay: %s", response.Body.String())
	}
}
func TestDockerTailTruncatesOverlongLine(t *testing.T) {
	cfg := config.Defaults()
	server := New(cfg, fakeDocker{containers: []logsource.Container{{ID: "abc", Name: "web"}}, tail: strings.Repeat("x", 2*logsource.MaxLineBytes) + "\nafter\n"}, nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/api/logs/tail?source=docker:abc", nil))
	var body struct{ Lines []string }
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || len(body.Lines) != 2 {
		t.Fatalf("unexpected tail: %d %v", response.Code, err)
	}
	if body.Lines[0] != strings.Repeat("x", logsource.MaxLineBytes)+logsource.TruncatedMarker || body.Lines[1] != "after" {
		t.Fatalf("long line not truncated: %d bytes", len(body.Lines[0]))
	}
}
func TestScanStreamStopsOnCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	lines := make(chan string)
	if err := pushLine(ctx, lines, "line"); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}
