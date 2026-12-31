package dockersource

import (
	"context"
	"encoding/binary"
	"errors"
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

func frame(stream byte, payload string) string {
	header := make([]byte, 8)
	header[0] = stream
	binary.BigEndian.PutUint32(header[4:], uint32(len(payload)))
	return string(header) + payload
}

func readTail(t *testing.T, contentType, body string) (string, error) {
	t.Helper()
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = io.WriteString(w, body)
	}))
	reader, err := client.Tail(context.Background(), "container-id", 10)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	return string(data), err
}

func TestTailDemultiplexesStdoutAndStderr(t *testing.T) {
	body := frame(1, "old\n") + frame(2, "warn\n") + frame(1, "par") + frame(1, "t\n") + frame(1, "")
	got, err := readTail(t, "application/vnd.docker.multiplexed-stream", body)
	if err != nil || got != "old\nwarn\npart\n" {
		t.Fatalf("tail = %q, %v", got, err)
	}
}

func TestTailDemultiplexesUnlabeledFrames(t *testing.T) {
	got, err := readTail(t, "application/octet-stream", frame(1, "a\n")+frame(2, "b\n"))
	if err != nil || got != "a\nb\n" {
		t.Fatalf("tail = %q, %v", got, err)
	}
}

func TestTailPassesRawStreamThrough(t *testing.T) {
	got, err := readTail(t, "application/vnd.docker.raw-stream", "tty line\r\nnext\n")
	if err != nil || got != "tty line\r\nnext\n" {
		t.Fatalf("tail = %q, %v", got, err)
	}
}

func TestTailRejectsMalformedFrames(t *testing.T) {
	bad := frame(1, "ok\n") + "\x01\x07\x00\x00\x00\x00\x00\x01x"
	if _, err := readTail(t, "application/vnd.docker.multiplexed-stream", bad); err == nil || !strings.Contains(err.Error(), "malformed") {
		t.Fatalf("expected malformed frame error, got %v", err)
	}
	truncated := frame(1, "complete\n")[:10]
	if _, err := readTail(t, "application/vnd.docker.multiplexed-stream", truncated); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected unexpected EOF, got %v", err)
	}
}

func TestTailReportsDockerSystemErrorFrames(t *testing.T) {
	for _, contentType := range []string{"application/vnd.docker.multiplexed-stream", "application/vnd.docker.raw-stream"} {
		got, err := readTail(t, contentType, frame(3, "Error grabbing logs: boom")+frame(1, "after\n"))
		if err == nil || !strings.Contains(err.Error(), "Error grabbing logs: boom") || got != "" {
			t.Fatalf("%s: tail = %q, %v", contentType, got, err)
		}
	}
}

func TestFollowRequestsNoHistory(t *testing.T) {
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("follow") != "1" || r.URL.Query().Get("tail") != "0" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/vnd.docker.multiplexed-stream")
		_, _ = io.WriteString(w, frame(1, "new\n"))
	}))
	reader, err := client.Follow(context.Background(), "container-id")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil || string(data) != "new\n" {
		t.Fatalf("follow = %q, %v", data, err)
	}
}

func TestFollowRejectsInvalidID(t *testing.T) {
	client := testClient(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	if _, err := client.Follow(context.Background(), "../etc/passwd"); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("unexpected error: %v", err)
	}
}
