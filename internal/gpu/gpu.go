package gpu

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Metric struct {
	Value  string `json:"value"`
	Unit   string `json:"unit,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type Device struct {
	Vendor      string `json:"vendor"`
	Index       int    `json:"index"`
	Model       string `json:"model"`
	Utilization Metric `json:"utilization"`
	MemoryUsed  Metric `json:"memory_used"`
	MemoryTotal Metric `json:"memory_total"`
	Temperature Metric `json:"temperature"`
	Power       Metric `json:"power"`
}

type Snapshot struct {
	Devices   []Device  `json:"devices"`
	Errors    []string  `json:"errors"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Runner interface {
	Run(context.Context, string, ...string) ([]byte, error)
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

type Collector struct {
	Runner   Runner
	Interval time.Duration
	Timeout  time.Duration
	mu       sync.RWMutex
	latest   Snapshot
}

func NewCollector(runner Runner, interval time.Duration) *Collector {
	if runner == nil {
		runner = ExecRunner{}
	}
	if interval < time.Second {
		interval = time.Second
	}
	return &Collector{Runner: runner, Interval: interval, Timeout: 5 * time.Second}
}

func (c *Collector) Collect(ctx context.Context) Snapshot {
	snapshot := Snapshot{UpdatedAt: time.Now().UTC(), Devices: []Device{}, Errors: []string{}}
	c.collectNVIDIA(ctx, &snapshot)
	c.collectIntel(ctx, &snapshot)
	c.mu.Lock()
	c.latest = snapshot
	c.mu.Unlock()
	return snapshot
}

func (c *Collector) Latest() Snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.latest
}

func (c *Collector) Start(ctx context.Context) {
	c.Collect(ctx)
	go func() {
		ticker := time.NewTicker(c.Interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.Collect(ctx)
			}
		}
	}()
}

func (c *Collector) collectNVIDIA(parent context.Context, snapshot *Snapshot) {
	ctx, cancel := c.commandContext(parent)
	defer cancel()
	output, err := c.Runner.Run(ctx, "nvidia-smi", "--query-gpu=name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw", "--format=csv,noheader,nounits")
	if err != nil {
		snapshot.Errors = append(snapshot.Errors, commandError("nvidia-smi", err))
		return
	}
	reader := csv.NewReader(strings.NewReader(string(output)))
	reader.FieldsPerRecord = 6
	reader.TrimLeadingSpace = true
	rows, err := reader.ReadAll()
	if err != nil {
		snapshot.Errors = append(snapshot.Errors, fmt.Sprintf("nvidia-smi output: %v", err))
		return
	}
	for index, row := range rows {
		snapshot.Devices = append(snapshot.Devices, Device{Vendor: "NVIDIA", Index: index, Model: strings.TrimSpace(row[0]), Utilization: numeric(row[1], "%"), MemoryUsed: numeric(row[2], "MiB"), MemoryTotal: numeric(row[3], "MiB"), Temperature: numeric(row[4], "°C"), Power: numeric(row[5], "W")})
	}
}

func (c *Collector) collectIntel(parent context.Context, snapshot *Snapshot) {
	ctx, cancel := c.commandContext(parent)
	defer cancel()
	output, err := c.Runner.Run(ctx, "xpu-smi", "discovery", "-j")
	if err != nil {
		snapshot.Errors = append(snapshot.Errors, commandError("xpu-smi", err))
		return
	}
	devices, err := ParseIntel(string(output))
	if err != nil {
		snapshot.Errors = append(snapshot.Errors, fmt.Sprintf("xpu-smi output: %v", err))
		return
	}
	snapshot.Devices = append(snapshot.Devices, devices...)
}

func (c *Collector) commandContext(parent context.Context) (context.Context, context.CancelFunc) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return context.WithTimeout(parent, timeout)
}

func commandError(command string, err error) string {
	if errors.Is(err, exec.ErrNotFound) {
		return command + " not found"
	}
	return command + ": " + err.Error()
}

func numeric(raw, unit string) Metric {
	value := strings.TrimSpace(raw)
	if value == "" || strings.EqualFold(value, "n/a") || value == "-" {
		return Metric{Value: "—"}
	}
	if _, err := strconv.ParseFloat(value, 64); err != nil {
		return Metric{Value: "—", Reason: "unsupported value"}
	}
	return Metric{Value: value, Unit: unit}
}

func ParseIntel(data string) ([]Device, error) {
	if strings.TrimSpace(data) == "" {
		return nil, nil
	}
	var payload any
	if err := decodeJSON(data, &payload); err != nil {
		return nil, err
	}
	items, ok := deviceMaps(payload)
	if !ok {
		return nil, errors.New("no device list in discovery output")
	}
	devices := make([]Device, 0, len(items))
	for index, item := range items {
		devices = append(devices, Device{Vendor: "Intel", Index: index, Model: firstString(item, "device_name", "name", "product_name", "device"), Utilization: firstMetric(item, "%", "gpu_util", "utilization", "render_util"), MemoryUsed: firstMetric(item, "MiB", "memory_used", "mem_used"), MemoryTotal: firstMetric(item, "MiB", "memory_total", "mem_total"), Temperature: firstMetric(item, "°C", "temperature", "gpu_temp"), Power: firstMetric(item, "W", "power", "power_usage")})
	}
	return devices, nil
}

func decodeJSON(data string, target any) error {
	return json.Unmarshal([]byte(data), target)
}

func deviceMaps(payload any) ([]map[string]any, bool) {
	root, ok := payload.(map[string]any)
	if !ok {
		return nil, false
	}
	for _, key := range []string{"device_list", "devices", "device_info", "device"} {
		if raw, exists := root[key]; exists {
			if list, ok := raw.([]any); ok {
				return mapsFromAny(list), true
			}
			if single, ok := raw.(map[string]any); ok {
				return []map[string]any{single}, true
			}
		}
	}
	return nil, false
}

func mapsFromAny(values []any) []map[string]any {
	result := make([]map[string]any, 0, len(values))
	for _, value := range values {
		if item, ok := value.(map[string]any); ok {
			result = append(result, item)
		}
	}
	return result
}

func firstString(values map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := values[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return "Unknown Intel GPU"
}

func firstMetric(values map[string]any, unit string, keys ...string) Metric {
	for _, key := range keys {
		if value, ok := values[key]; ok {
			return numeric(fmt.Sprint(value), unit)
		}
	}
	return Metric{Value: "—"}
}
