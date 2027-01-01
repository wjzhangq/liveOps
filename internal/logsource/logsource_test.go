package logsource

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRingKeepsNewestLines(t *testing.T) {
	ring := NewRing(3)
	for _, line := range []string{"one", "two", "three", "four"} {
		ring.Add(line)
	}
	got := ring.Snapshot()
	if len(got) != 3 || got[0] != "two" || got[2] != "four" {
		t.Fatalf("unexpected ring snapshot: %#v", got)
	}
	got[0] = "changed"
	if ring.Snapshot()[0] != "two" {
		t.Fatal("Snapshot exposed mutable ring state")
	}
}

func TestTailFileReturnsLastLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte("one\ntwo\nthree\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := TailFile(path, 2)
	if err != nil || len(got) != 2 || got[0] != "two" || got[1] != "three" {
		t.Fatalf("TailFile() = %#v, %v", got, err)
	}
}

func TestFollowFileTracksRenameRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	if err := os.WriteFile(path, []byte("first\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lines := make(chan string, 4)
	done := make(chan error, 1)
	go func() {
		done <- FollowFile(ctx, path, 10*time.Millisecond, func(line string) error { lines <- line; return nil })
	}()
	select {
	case <-lines:
	case <-time.After(time.Second):
		t.Fatal("initial line was not followed")
	}
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("second\n"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case line := <-lines:
		if line != "second" {
			t.Fatalf("got %q", line)
		}
	case <-time.After(time.Second):
		t.Fatal("rotated file was not followed")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestFollowFileSurvivesTruncation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte("old line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lines := make(chan string, 4)
	done := make(chan error, 1)
	go func() {
		done <- FollowFile(ctx, path, 10*time.Millisecond, func(line string) error { lines <- line; return nil })
	}()
	<-lines
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if err := os.WriteFile(path, []byte("new line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case line := <-lines:
		if line != "new line" {
			t.Fatalf("got %q", line)
		}
	case <-time.After(time.Second):
		t.Fatal("truncated file was not followed")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestCatalogKeepsFilesWhenDockerUnavailable(t *testing.T) {
	catalog := Catalog{Files: map[string]string{"z": "/z.log", "a": "/a.log"}, Docker: unavailableDocker{}}
	items, err := catalog.List(context.Background(), true)
	if err == nil || len(items) != 2 || items[0].Name != "a" || items[1].Name != "z" {
		t.Fatalf("List() = %#v, %v", items, err)
	}
}

func TestCatalogBoundsDockerListing(t *testing.T) {
	docker := &deadlineDocker{}
	catalog := Catalog{Docker: docker}
	items, err := catalog.List(context.Background(), true)
	end := time.Now()
	if err != nil || len(items) != 1 {
		t.Fatalf("List() = %#v, %v", items, err)
	}
	if docker.deadline.After(end.Add(3 * time.Second)) {
		t.Fatalf("Docker listing deadline %v after return, want at most 3s", docker.deadline.Sub(end))
	}
}

type deadlineDocker struct {
	unavailableDocker
	deadline time.Time
}

func (d *deadlineDocker) Running(ctx context.Context) ([]Container, error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return nil, errors.New("Docker listing has no deadline")
	}
	d.deadline = deadline
	return []Container{{ID: "abc", Name: "/web"}}, nil
}

type unavailableDocker struct{}

func (unavailableDocker) Running(context.Context) ([]Container, error) {
	return nil, errors.New("not available")
}
func (unavailableDocker) Follow(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not available")
}
func (unavailableDocker) Tail(context.Context, string, int) (io.ReadCloser, error) {
	return nil, errors.New("not available")
}

func TestCatalogDoesNotExposeUnconfiguredFiles(t *testing.T) {
	catalog := Catalog{Files: map[string]string{"known": "/var/log/known.log"}}
	_, err := catalog.Resolve(context.Background(), "file:unknown", false)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected resolve error: %v", err)
	}
}
