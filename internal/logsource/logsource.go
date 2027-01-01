package logsource

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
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
	lines := make([]string, 0, limit)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if len(lines) == limit {
			copy(lines, lines[1:])
			lines[len(lines)-1] = line
		} else {
			lines = append(lines, line)
		}
	}
	return lines, scanner.Err()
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
	defer file.Close()
	if fromEnd {
		info, statErr := file.Stat()
		if statErr != nil {
			return statErr
		}
		if _, err := file.Seek(info.Size(), io.SeekStart); err != nil {
			return err
		}
	}
	reader := bufio.NewReader(file)
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	var offset int64
	if fromEnd {
		info, _ := file.Stat()
		offset = info.Size()
	}
	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			offset += int64(len(line))
			if err := emit(strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")); err != nil {
				return err
			}
		}
		if readErr == nil {
			continue
		}
		if !errors.Is(readErr, io.EOF) {
			return readErr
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
		if current.Size() < offset {
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return err
			}
			reader.Reset(file)
			offset = 0
			continue
		}
		pathInfo, pathErr := os.Stat(path)
		if pathErr == nil && !os.SameFile(current, pathInfo) {
			newFile, openErr := os.Open(path)
			if openErr != nil {
				continue
			}
			_ = file.Close()
			file = newFile
			reader.Reset(file)
			offset = 0
			continue
		}
	}
}

type Ring struct {
	mu    sync.Mutex
	lines []string
	limit int
}

func NewRing(limit int) *Ring {
	if limit < 1 {
		limit = 1
	}
	return &Ring{limit: limit, lines: make([]string, 0, limit)}
}
func (r *Ring) Add(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) == r.limit {
		copy(r.lines, r.lines[1:])
		r.lines[len(r.lines)-1] = line
		return
	}
	r.lines = append(r.lines, line)
}
func (r *Ring) Snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.lines...)
}
