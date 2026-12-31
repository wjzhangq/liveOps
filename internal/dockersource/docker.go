package dockersource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"logview/internal/logsource"
)

type Client struct {
	Socket  string
	Client  *http.Client
	BaseURL string
}

func New(socket string) *Client {
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	return &Client{Socket: socket, Client: &http.Client{Transport: transport, Timeout: 0}}
}

func (c *Client) baseURL() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return "http://docker"
}

func (c *Client) request(ctx context.Context, method, path string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL()+path, nil)
	if err != nil {
		return nil, err
	}
	response, err := c.Client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		defer response.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return nil, fmt.Errorf("Docker API returned %s: %s", response.Status, strings.TrimSpace(string(body)))
	}
	if response.Body == nil {
		return nil, errors.New("Docker API returned an empty response body")
	}
	return response, nil
}

func (c *Client) Running(ctx context.Context) ([]logsource.Container, error) {
	response, err := c.request(ctx, http.MethodGet, "/containers/json?all=false")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var values []struct {
		ID    string   `json:"Id"`
		Names []string `json:"Names"`
	}
	if err := json.NewDecoder(response.Body).Decode(&values); err != nil {
		return nil, err
	}
	containers := make([]logsource.Container, 0, len(values))
	for _, item := range values {
		name := item.ID
		if len(item.Names) > 0 {
			name = strings.TrimPrefix(item.Names[0], "/")
		}
		containers = append(containers, logsource.Container{ID: item.ID, Name: name})
	}
	return containers, nil
}

func (c *Client) Follow(ctx context.Context, id string) (io.ReadCloser, error) {
	return c.logs(ctx, id, 0, true)
}
func (c *Client) Tail(ctx context.Context, id string, limit int) (io.ReadCloser, error) {
	return c.logs(ctx, id, limit, false)
}
func (c *Client) logs(ctx context.Context, id string, limit int, follow bool) (io.ReadCloser, error) {
	if strings.ContainsAny(id, "/?#\r\n") {
		return nil, errors.New("invalid container ID")
	}
	if strings.TrimSpace(id) == "" || len(id) > 128 {
		return nil, errors.New("invalid container ID")
	}
	if limit < 1 {
		limit = 100
	}
	query := url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"0"}, "tail": {strconv.Itoa(limit)}}
	if follow {
		query.Set("follow", "1")
	}
	response, err := c.request(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/logs?"+query.Encode())
	if err != nil {
		return nil, err
	}
	if strings.Contains(response.Header.Get("Content-Type"), "application/vnd.docker.raw-stream") {
		_ = response.Body.Close()
		return nil, errors.New("Docker raw stream framing is not supported")
	}
	return &cancelReadCloser{ReadCloser: response.Body, cancel: func() { _ = response.Body.Close() }}, nil
}

type cancelReadCloser struct {
	io.ReadCloser
	cancel func()
}

func (c *cancelReadCloser) Close() error { c.cancel(); return c.ReadCloser.Close() }
func Probe(socket string) error {
	client := New(socket)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := client.Running(ctx)
	return err
}
