package dockersource

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testClient(t *testing.T, handler http.Handler) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &Client{Client: server.Client(), BaseURL: server.URL}
}

func TestRunningDecodesContainers(t *testing.T) {
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/json" || r.URL.Query().Get("all") != "false" {
			t.Fatalf("unexpected request: %s", r.URL.String())
		}
		_, _ = io.WriteString(w, `[{"Id":"abc123","Names":["/web"]}]`)
	}))
	containers, err := client.Running(context.Background())
	if err != nil || len(containers) != 1 || containers[0].ID != "abc123" || containers[0].Name != "web" {
		t.Fatalf("Running() = %#v, %v", containers, err)
	}
}

func TestTailDoesNotFollowAndRequestsLimit(t *testing.T) {
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("follow") != "" || r.URL.Query().Get("tail") != "7" {
			t.Fatalf("unexpected query: %s", r.URL.RawQuery)
		}
		_, _ = io.WriteString(w, "old\nnew\n")
	}))
	reader, err := client.Tail(context.Background(), "container-id", 7)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil || string(data) != "old\nnew\n" {
		t.Fatalf("tail = %q, %v", data, err)
	}
}

func TestFollowCancelsActiveHTTPStream(t *testing.T) {
	started := make(chan struct{})
	closed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
		close(closed)
	}))
	defer server.Close()
	client := &Client{Client: server.Client(), BaseURL: server.URL}
	ctx, cancel := context.WithCancel(context.Background())
	reader, err := client.Follow(ctx, "container-id")
	if err != nil {
		t.Fatal(err)
	}
	<-started
	cancel()
	_ = reader.Close()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("stream was not canceled")
	}
}

func TestFollowRejectsRawDockerStream(t *testing.T) {
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
		_, _ = io.WriteString(w, "bytes")
	}))
	if _, err := client.Follow(context.Background(), "container-id"); err == nil {
		t.Fatal("expected raw stream rejection")
	}
}

func TestFollowRejectsInvalidID(t *testing.T) {
	client := testClient(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	if _, err := client.Follow(context.Background(), "../etc/passwd"); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("unexpected error: %v", err)
	}
}
