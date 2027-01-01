package httpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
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
func TestRootRedirectsToWeb(t *testing.T) {
	server := New(config.Defaults(), nil, nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/", nil))
	if response.Code != http.StatusFound || response.Header().Get("Location") != "/web/" {
		t.Fatalf("got %d %q", response.Code, response.Header().Get("Location"))
	}
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/web/", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "<title>liveops</title>") {
		t.Fatalf("unexpected /web/ response: %d", response.Code)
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

type missingGPURunner struct{}

func (missingGPURunner) Run(context.Context, string, ...string) ([]byte, error) {
	return nil, exec.ErrNotFound
}

func TestHandleGPUReturnsSharedSnapshot(t *testing.T) {
	collector := gpu.NewCollector(missingGPURunner{}, 0)
	collector.Collect(context.Background())
	server := New(config.Defaults(), nil, collector)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/api/gpu", nil))
	if response.Code != 200 || !strings.Contains(response.Body.String(), "updated_at") || !strings.Contains(response.Body.String(), `"devices":[]`) {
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
func fileStreamServer(t *testing.T, path string) (*Server, *httptest.Server) {
	t.Helper()
	cfg := config.Defaults()
	cfg.Log.Files = map[string]string{"app": path}
	server := New(cfg, nil, nil)
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	return server, httpServer
}
func openStream(t *testing.T, ctx context.Context, url string) *http.Response {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, "GET", url+"/api/logs/stream?source=file:app", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = response.Body.Close() })
	return response
}
func readUntil(t *testing.T, reader *bufio.Reader, want string) {
	t.Helper()
	var seen strings.Builder
	for {
		line, err := reader.ReadString('\n')
		seen.WriteString(line)
		if strings.TrimRight(line, "\n") == want {
			return
		}
		if err != nil {
			t.Fatalf("stream ended before %q: %v\n%s", want, err, seen.String())
		}
	}
}
func TestStreamSendsHeartbeat(t *testing.T) {
	path := t.TempDir() + "/app.log"
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	server, httpServer := fileStreamServer(t, path)
	server.heartbeat = 20 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	response := openStream(t, ctx, httpServer.URL)
	readUntil(t, bufio.NewReader(response.Body), ": ping")
}
func TestStreamReportsMissingFileAsFailureEvent(t *testing.T) {
	_, httpServer := fileStreamServer(t, t.TempDir()+"/missing.log")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	response := openStream(t, ctx, httpServer.URL)
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "event: failure\ndata: ") || strings.Contains(string(body), "event: error") {
		t.Fatalf("unexpected stream: %s", body)
	}
}
func TestStreamRejectsConnectionsBeyondLimit(t *testing.T) {
	path := t.TempDir() + "/app.log"
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	server, httpServer := fileStreamServer(t, path)
	server.streams = make(chan struct{}, 1)
	server.streamWait = 100 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	firstCtx, closeFirst := context.WithCancel(ctx)
	first := openStream(t, firstCtx, httpServer.URL)
	readUntil(t, bufio.NewReader(first.Body), ": connected")
	second := openStream(t, ctx, httpServer.URL)
	if second.StatusCode != http.StatusServiceUnavailable || second.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("got %d %q", second.StatusCode, second.Header.Get("Content-Type"))
	}
	closeFirst()
	if third := openStream(t, ctx, httpServer.URL); third.StatusCode != http.StatusOK {
		t.Fatalf("replacement stream got %d after the previous one closed", third.StatusCode)
	}
}
func TestStreamWaitsBrieflyForReleasedSlot(t *testing.T) {
	path := t.TempDir() + "/app.log"
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	server, httpServer := fileStreamServer(t, path)
	server.streams = make(chan struct{}, 1)
	server.streams <- struct{}{}
	time.AfterFunc(50*time.Millisecond, func() { <-server.streams })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if response := openStream(t, ctx, httpServer.URL); response.StatusCode != http.StatusOK {
		t.Fatalf("replacement stream got %d while the previous slot was being released", response.StatusCode)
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
