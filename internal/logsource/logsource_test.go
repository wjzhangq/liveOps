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
	if err := <-done; err == nil || err == io.EOF {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestCatalogDoesNotExposeUnconfiguredFiles(t *testing.T) {
	catalog := Catalog{Files: map[string]string{"known": "/var/log/known.log"}}
	_, err := catalog.Resolve(context.Background(), "file:unknown", false)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected resolve error: %v", err)
	}
}
