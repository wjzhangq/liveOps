package logsource

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"
	"unicode/utf8"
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

func TestRingWrapsInOrder(t *testing.T) {
	ring := NewRing(4)
	for i := 0; i < 11; i++ {
		ring.Add(strconv.Itoa(i))
	}
	if got := strings.Join(ring.Snapshot(), ","); got != "7,8,9,10" {
		t.Fatalf("Snapshot() = %s", got)
	}
}

func TestTailFileMatchesFullScanAcrossBlocks(t *testing.T) {
	dir := t.TempDir()
	var lines []string
	for i := 0; i < 20000; i++ {
		lines = append(lines, fmt.Sprintf("line %d %s", i, strings.Repeat("x", i%97)))
	}
	cases := map[string]string{
		"lf":            strings.Join(lines, "\n") + "\n",
		"no-final-lf":   strings.Join(lines, "\n"),
		"crlf":          strings.Join(lines, "\r\n") + "\r\n",
		"blank-lines":   strings.Join(lines, "\n\n") + "\n",
		"trailing-gaps": strings.Join(lines, "\n") + "\n\n\n",
	}
	for name, content := range cases {
		path := filepath.Join(dir, name+".log")
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		all := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
		if strings.HasSuffix(content, "\n") {
			all = all[:len(all)-1]
		}
		for _, limit := range []int{1, 2, 999, 10000, 50000} {
			got, err := TailFile(path, limit)
			if err != nil {
				t.Fatalf("%s/%d: %v", name, limit, err)
			}
			want := all[max(len(all)-limit, 0):]
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("%s/%d: got %d lines ending %q, want %d ending %q", name, limit, len(got), got[len(got)-1], len(want), want[len(want)-1])
			}
		}
	}
}

// shrinkingReader reports size bytes but returns only the first `short` bytes
// of any read below offset `cut`, as if the file was truncated mid-scan.
type shrinkingReader struct {
	data []byte
	cut  int64
}

func (s shrinkingReader) ReadAt(p []byte, off int64) (int, error) {
	if off >= s.cut {
		return copy(p, s.data[off:]), nil
	}
	return copy(p, s.data[off:s.cut]), io.EOF
}

func TestTailStartIgnoresStaleBytesOnShortRead(t *testing.T) {
	data := []byte(strings.Repeat("a\n", tailBlockSize))
	reader := shrinkingReader{data: data, cut: int64(len(data)) - tailBlockSize - 10}
	start, err := tailStart(reader, int64(len(data)), tailBlockSize/2+20)
	if err != nil {
		t.Fatal(err)
	}
	if start != 0 {
		t.Fatalf("tailStart() = %d, want 0 after short read", start)
	}
}

func TestTailFileEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.log")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := TailFile(path, 10)
	if err != nil || len(got) != 0 {
		t.Fatalf("TailFile() = %#v, %v", got, err)
	}
}

func TestTailFileTruncatesOverlongLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	long := strings.Repeat("é", 3*1024*1024)
	if err := os.WriteFile(path, []byte("before\n"+long+"\nafter\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := TailFile(path, 3)
	if err != nil {
		t.Fatalf("TailFile() error = %v", err)
	}
	if len(got) != 3 || got[0] != "before" || got[2] != "after" {
		t.Fatalf("unexpected lines: %d", len(got))
	}
	if !strings.HasSuffix(got[1], TruncatedMarker) || len(got[1]) > MaxLineBytes+len(TruncatedMarker) || !utf8.ValidString(got[1]) {
		t.Fatalf("long line not truncated cleanly: len=%d suffix=%q", len(got[1]), got[1][len(got[1])-20:])
	}
}

func TestScanLinesSplitsChunkedInput(t *testing.T) {
	input := "a\r\nbb\n\n" + strings.Repeat("z", MaxLineBytes+10) + "\nlast"
	var got []string
	err := ScanLines(iotest.HalfReader(strings.NewReader(input)), func(line string) error { got = append(got, line); return nil })
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a", "bb", "", strings.Repeat("z", MaxLineBytes) + TruncatedMarker, "last"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("ScanLines() = %d lines, first %q", len(got), got[0])
	}
}

func TestScanLinesStopsOnEmitError(t *testing.T) {
	stop := errors.New("stop")
	err := ScanLines(strings.NewReader("a\nb\n"), func(string) error { return stop })
	if !errors.Is(err, stop) {
		t.Fatalf("ScanLines() = %v", err)
	}
}

func TestFollowFileTruncatesOverlongLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte(strings.Repeat("y", 3*MaxLineBytes)+"\nnext\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lines, cancel, done := followLines(t, path)
	defer cancel()
	expectLine(t, lines, strings.Repeat("y", MaxLineBytes)+TruncatedMarker)
	expectLine(t, lines, "next")
	cancel()
	<-done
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

func followLines(t *testing.T, path string) (<-chan string, context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	lines := make(chan string, 16)
	done := make(chan error, 1)
	go func() {
		done <- FollowFile(ctx, path, 5*time.Millisecond, func(line string) error { lines <- line; return nil })
	}()
	return lines, cancel, done
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func expectLine(t *testing.T, lines <-chan string, want string) {
	t.Helper()
	select {
	case line := <-lines:
		if line != want {
			t.Fatalf("got %q, want %q", line, want)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for %q", want)
	}
}

func TestFollowFileJoinsLineWrittenInChunks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte("ready\nhello "), 0600); err != nil {
		t.Fatal(err)
	}
	lines, cancel, done := followLines(t, path)
	defer cancel()
	expectLine(t, lines, "ready")
	// Give the follower several polls at EOF with only the first chunk on disk.
	time.Sleep(50 * time.Millisecond)
	appendFile(t, path, "world\r\nnext\n")
	expectLine(t, lines, "hello world")
	expectLine(t, lines, "next")
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestFollowFileFlushesPartialLineOnTruncation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte("ready\nunfinished"), 0600); err != nil {
		t.Fatal(err)
	}
	lines, cancel, done := followLines(t, path)
	defer cancel()
	expectLine(t, lines, "ready")
	time.Sleep(30 * time.Millisecond)
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	expectLine(t, lines, "unfinished")
	appendFile(t, path, "after\n")
	expectLine(t, lines, "after")
	cancel()
	<-done
}

func TestFollowFileFlushesPartialLineOnRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte("ready\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lines, cancel, done := followLines(t, path)
	defer cancel()
	expectLine(t, lines, "ready")
	appendFile(t, path, "tail of old")
	time.Sleep(30 * time.Millisecond)
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("fresh\n"), 0600); err != nil {
		t.Fatal(err)
	}
	expectLine(t, lines, "tail of old")
	expectLine(t, lines, "fresh")
	cancel()
	<-done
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
