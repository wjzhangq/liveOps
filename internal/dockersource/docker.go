package dockersource

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"liveops/internal/logsource"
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
		query.Set("tail", "0")
	}
	response, err := c.request(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/logs?"+query.Encode())
	if err != nil {
		return nil, err
	}
	return &logReader{Reader: newStreamReader(response.Header.Get("Content-Type"), response.Body), body: response.Body}, nil
}

type logReader struct {
	io.Reader
	body io.Closer
}

func (r *logReader) Close() error { return r.body.Close() }

// Docker daemons before API 1.42 label multiplexed (non-TTY) logs as raw-stream
// or octet-stream, so anything not labeled multiplexed is sniffed: a frame header
// starts with stream byte 0-3, which TTY text does not.
func newStreamReader(contentType string, body io.Reader) io.Reader {
	if strings.Contains(contentType, "application/vnd.docker.multiplexed-stream") {
		return &demuxReader{source: body}
	}
	return &sniffReader{source: bufio.NewReader(body)}
}

type sniffReader struct {
	source *bufio.Reader
	reader io.Reader
}

func (r *sniffReader) Read(p []byte) (int, error) {
	if r.reader == nil {
		first, err := r.source.Peek(1)
		if len(first) == 0 {
			return 0, err
		}
		r.reader = r.source
		if first[0] <= systemErrStream {
			if header, _ := r.source.Peek(8); len(header) == 8 && header[1] == 0 && header[2] == 0 && header[3] == 0 {
				r.reader = &demuxReader{source: r.source}
			}
		}
	}
	return r.reader.Read(p)
}

// systemErrStream frames carry a daemon error such as "Error grabbing logs".
const systemErrStream = 3

// demuxReader merges stdout and stderr payloads from Docker's 8-byte framed stream:
// byte 0 is the stream type, bytes 4-7 the big-endian payload length.
type demuxReader struct {
	source    io.Reader
	remaining uint32
	header    [8]byte
	err       error
}

func (r *demuxReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	for r.remaining == 0 {
		if _, err := io.ReadFull(r.source, r.header[:]); err != nil {
			return 0, err
		}
		if r.header[0] > systemErrStream || r.header[1] != 0 || r.header[2] != 0 || r.header[3] != 0 {
			return 0, fmt.Errorf("malformed Docker stream frame header %x", r.header)
		}
		r.remaining = binary.BigEndian.Uint32(r.header[4:])
		if r.header[0] == systemErrStream {
			message, _ := io.ReadAll(io.LimitReader(r.source, int64(min(r.remaining, 4096))))
			r.err = fmt.Errorf("Docker log stream error: %s", strings.TrimSpace(string(message)))
		}
		if r.err != nil {
			return 0, r.err
		}
	}
	if uint32(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.source.Read(p)
	r.remaining -= uint32(n)
	if errors.Is(err, io.EOF) && r.remaining > 0 {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}
