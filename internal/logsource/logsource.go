package logsource

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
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

type DockerClient interface {
	Running(context.Context) ([]Container, error)
	Follow(context.Context, string) (io.ReadCloser, error)
}

func (c Catalog) List(ctx context.Context, dockerEnabled bool) ([]Source, error) {
	items := make([]Source, 0, len(c.Files))
	for alias, path := range c.Files {
		items = append(items, Source{ID: "file:" + alias, Name: alias, Kind: "file", Path: path})
	}
	if !dockerEnabled || c.Docker == nil {
		return items, nil
	}
	containers, err := c.Docker.Running(ctx)
	if err != nil {
		if len(items) > 0 {
			return items, fmt.Errorf("list Docker containers: %w", err)
		}
		return nil, fmt.Errorf("list Docker containers: %w", err)
	}
	for _, container := range containers {
		name := strings.TrimPrefix(container.Name, "/")
		items = append(items, Source{ID: "docker:" + container.ID, Name: name, Kind: "docker"})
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
	if poll <= 0 {
		poll = 200 * time.Millisecond
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadString('\n')
		if readErr == nil {
			if err := emit(strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")); err != nil {
				return err
			}
			continue
		}
		if !errors.Is(readErr, io.EOF) {
			return readErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
		current, statErr := file.Stat()
		if statErr != nil {
			return statErr
		}
		pathInfo, pathErr := os.Stat(path)
		if pathErr == nil && (!os.SameFile(current, pathInfo) || pathInfo.Size() < current.Size()) {
			if pathInfo.Size() < current.Size() && os.SameFile(current, pathInfo) {
				if _, err := file.Seek(0, io.SeekStart); err != nil {
					return err
				}
				reader.Reset(file)
				continue
			}
			newFile, err := os.Open(path)
			if err != nil {
				continue
			}
			_ = file.Close()
			file = newFile
			reader.Reset(file)
		}
		if _, err := reader.Peek(1); err != nil && !errors.Is(err, io.EOF) {
			return err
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
