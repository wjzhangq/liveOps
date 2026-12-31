package logsource

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Source struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Path string `json:"-"`
}
type Catalog struct {
	Files  map[string]string
	Docker DockerClient
}
type Container struct {
	ID   string
	Name string
}

const dockerListTimeout = 3 * time.Second

type DockerClient interface {
	Running(context.Context) ([]Container, error)
	Follow(context.Context, string) (io.ReadCloser, error)
	Tail(context.Context, string, int) (io.ReadCloser, error)
}

func (c Catalog) List(ctx context.Context, dockerEnabled bool) ([]Source, error) {
	items := make([]Source, 0, len(c.Files))
	aliases := make([]string, 0, len(c.Files))
	for alias := range c.Files {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	for _, alias := range aliases {
		items = append(items, Source{ID: "file:" + alias, Name: alias, Kind: "file", Path: c.Files[alias]})
	}
	if !dockerEnabled || c.Docker == nil {
		return items, nil
	}
	dockerCtx, cancel := context.WithTimeout(ctx, dockerListTimeout)
	defer cancel()
	containers, err := c.Docker.Running(dockerCtx)
	if err != nil {
		if len(items) > 0 {
			return items, fmt.Errorf("list Docker containers: %w", err)
		}
		return nil, fmt.Errorf("list Docker containers: %w", err)
	}
	for _, container := range containers {
		items = append(items, Source{ID: "docker:" + container.ID, Name: strings.TrimPrefix(container.Name, "/"), Kind: "docker"})
	}
	return items, nil
}
func (c Catalog) Resolve(ctx context.Context, id string, dockerEnabled bool) (Source, error) {
	items, listErr := c.List(ctx, dockerEnabled)
	for _, item := range items {
		if item.ID == id {
			return item, nil
		}
	}
	if listErr != nil {
		return Source{}, listErr
	}
	return Source{}, errors.New("unknown log source")
}
func TailFile(path string, limit int) ([]string, error) {
	if limit < 1 {
		return []string{}, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	start, err := tailStart(file, size, limit)
	if err != nil {
		return nil, err
	}
	ring := NewRing(limit)
	if err := ScanLines(io.NewSectionReader(file, start, size-start), func(line string) error {
		ring.Add(line)
		return nil
	}); err != nil {
		return nil, err
	}
	return ring.Snapshot(), nil
}

const tailBlockSize = 64 * 1024

// tailStart scans backwards from size in blocks and returns the offset where
// the last limit lines begin.
func tailStart(file io.ReaderAt, size int64, limit int) (int64, error) {
	if size == 0 {
		return 0, nil
	}
	end := size
	last := make([]byte, 1)
	if _, err := file.ReadAt(last, size-1); err != nil {
		return 0, err
	}
	if last[0] == '\n' {
		end--
	}
	block := make([]byte, tailBlockSize)
	found := 0
	for pos := end; pos > 0; {
		n := int64(len(block))
		if pos < n {
			n = pos
		}
		pos -= n
		chunk := block[:n]
		read, err := file.ReadAt(chunk, pos)
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		if read < len(chunk) {
			// The file shrank during the scan; reading from the start stays
			// correct because the caller keeps only the last limit lines.
			return 0, nil
		}
		for i := len(chunk); ; {
			i = bytes.LastIndexByte(chunk[:i], '\n')
			if i < 0 {
				break
			}
			found++
			if found == limit {
				return pos + int64(i) + 1, nil
			}
		}
	}
	return 0, nil
}

// ScanLines calls emit for every line in r, including a final unterminated
// line. Lines longer than MaxLineBytes are truncated and marked.
func ScanLines(r io.Reader, emit func(string) error) error {
	reader := newLineReader(r, MaxLineBytes)
	for {
		line, err := reader.next()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return err
			}
			if line, ok := reader.flush(); ok {
				return emit(line)
			}
			return nil
		}
		if err := emit(line); err != nil {
			return err
		}
	}
}

// MaxLineBytes caps the bytes kept per log line; longer lines are cut and
// end with TruncatedMarker.
const MaxLineBytes = 64 * 1024

const TruncatedMarker = "…[truncated]"

// lineReader splits a stream into lines of at most MaxLineBytes. At EOF it
// keeps an unterminated line pending so later reads can complete it.
type lineReader struct {
	reader    *bufio.Reader
	max       int
	pending   []byte
	truncated bool
	consumed  int64
}

func newLineReader(r io.Reader, limit int) *lineReader {
	return &lineReader{reader: bufio.NewReaderSize(r, 64*1024), max: limit}
}

func (l *lineReader) reset(r io.Reader) {
	l.reader.Reset(r)
	l.pending = l.pending[:0]
	l.truncated = false
	l.consumed = 0
}

// next returns the next newline-terminated line. Errors, including io.EOF,
// leave any unterminated line pending.
func (l *lineReader) next() (string, error) {
	for {
		chunk, err := l.reader.ReadSlice('\n')
		l.consumed += int64(len(chunk))
		complete := err == nil
		if complete {
			chunk = chunk[:len(chunk)-1]
		}
		if room := l.max - len(l.pending); len(chunk) > room {
			chunk = chunk[:max(room, 0)]
			l.truncated = true
		}
		l.pending = append(l.pending, chunk...)
		if complete {
			line, _ := l.flush()
			return line, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return "", err
		}
	}
}

// flush returns and clears the pending unterminated line.
func (l *lineReader) flush() (string, bool) {
	if len(l.pending) == 0 && !l.truncated {
		return "", false
	}
	line := l.pending
	if l.truncated {
		line = trimPartialRune(line)
	} else {
		line = bytes.TrimSuffix(line, []byte{'\r'})
	}
	text := string(line)
	if l.truncated {
		text += TruncatedMarker
	}
	l.pending = l.pending[:0]
	l.truncated = false
	return text, true
}

func trimPartialRune(b []byte) []byte {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return b[:i]
			}
			break
		}
	}
	return b
}

func FollowFile(ctx context.Context, path string, poll time.Duration, emit func(string) error) error {
	return followFile(ctx, path, poll, false, emit)
}

func FollowFileFromEnd(ctx context.Context, path string, poll time.Duration, emit func(string) error) error {
	return followFile(ctx, path, poll, true, emit)
}

func followFile(ctx context.Context, path string, poll time.Duration, fromEnd bool, emit func(string) error) error {
	if poll <= 0 {
		poll = 200 * time.Millisecond
	}
	if ctx == nil {
		ctx = context.Background()
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if fromEnd {
		info, statErr := file.Stat()
		if statErr != nil {
			return statErr
		}
		if _, err := file.Seek(info.Size(), io.SeekStart); err != nil {
			return err
		}
	}
	reader := newLineReader(file, MaxLineBytes)
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	var base int64
	if fromEnd {
		info, _ := file.Stat()
		base = info.Size()
	}
	// drain emits complete lines until EOF; a trailing partial line stays pending.
	drain := func() error {
		for {
			line, readErr := reader.next()
			if readErr != nil {
				if errors.Is(readErr, io.EOF) {
					return nil
				}
				return readErr
			}
			if err := emit(line); err != nil {
				return err
			}
		}
	}
	flushPartial := func() error {
		if line, ok := reader.flush(); ok {
			return emit(line)
		}
		return nil
	}
	for {
		if err := drain(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		current, statErr := file.Stat()
		if statErr != nil {
			return statErr
		}
		if current.Size() < base+reader.consumed {
			if err := flushPartial(); err != nil {
				return err
			}
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return err
			}
			reader.reset(file)
			base = 0
			continue
		}
		pathInfo, pathErr := os.Stat(path)
		if pathErr == nil && !os.SameFile(current, pathInfo) {
			newFile, openErr := os.Open(path)
			if openErr != nil {
				continue
			}
			if err := drain(); err != nil {
				_ = newFile.Close()
				return err
			}
			if err := flushPartial(); err != nil {
				_ = newFile.Close()
				return err
			}
			_ = file.Close()
			file = newFile
			reader.reset(file)
			base = 0
			continue
		}
	}
}

type Ring struct {
	mu    sync.Mutex
	lines []string
	start int
	limit int
}

func NewRing(limit int) *Ring {
	if limit < 1 {
		limit = 1
	}
	return &Ring{limit: limit, lines: make([]string, 0, min(limit, 1024))}
}
func (r *Ring) Add(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) < r.limit {
		r.lines = append(r.lines, line)
		return
	}
	r.lines[r.start] = line
	r.start = (r.start + 1) % r.limit
}
func (r *Ring) Snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.lines))
	out = append(out, r.lines[r.start:]...)
	return append(out, r.lines[:r.start]...)
}
