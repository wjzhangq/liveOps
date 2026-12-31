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
	if ctx == nil {
		ctx = context.Background()
	}
	snapshot := Snapshot{UpdatedAt: time.Now().UTC(), Devices: []Device{}, Errors: []string{}}
	c.collectNVIDIA(ctx, &snapshot)
	c.collectIntel(ctx, &snapshot)
	c.mu.Lock()
	c.latest = snapshot
	c.mu.Unlock()
	return cloneSnapshot(snapshot)
}
func (c *Collector) Latest() Snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.latest.UpdatedAt.IsZero() {
		return Snapshot{Devices: []Device{}, Errors: []string{}}
	}
	return cloneSnapshot(c.latest)
}
func cloneSnapshot(s Snapshot) Snapshot {
	return Snapshot{Devices: append([]Device(nil), s.Devices...), Errors: append([]string(nil), s.Errors...), UpdatedAt: s.UpdatedAt}
}
func (c *Collector) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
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
func (c *Collector) commandContext(parent context.Context) (context.Context, context.CancelFunc) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return context.WithTimeout(parent, timeout)
}
func (c *Collector) collectNVIDIA(parent context.Context, snapshot *Snapshot) {
	ctx, cancel := c.commandContext(parent)
	defer cancel()
	out, err := c.Runner.Run(ctx, "nvidia-smi", "--query-gpu=name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw", "--format=csv,noheader,nounits")
	if err != nil {
		snapshot.Errors = append(snapshot.Errors, commandError("nvidia-smi", err))
		return
	}
	reader := csv.NewReader(strings.NewReader(string(out)))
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
	out, err := c.Runner.Run(ctx, "xpu-smi", "-d", "0", "-c", "1")
	if err != nil {
		snapshot.Errors = append(snapshot.Errors, commandError("xpu-smi", err))
		return
	}
	devices, err := parseIntelText(string(out))
	if err != nil {
		snapshot.Errors = append(snapshot.Errors, fmt.Sprintf("xpu-smi output: %v", err))
		return
	}
	snapshot.Devices = append(snapshot.Devices, devices...)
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
func parseIntelText(data string) ([]Device, error) {
	var current *Device
	devices := []Device{}
	for _, raw := range strings.Split(data, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(line), "device ") {
			if current != nil {
				devices = append(devices, *current)
			}
			_, name, ok := strings.Cut(line, ":")
			if !ok {
				return nil, errors.New("invalid device header")
			}
			current = &Device{Vendor: "Intel", Index: len(devices), Model: strings.TrimSpace(name), Utilization: Metric{Value: "—"}, MemoryUsed: Metric{Value: "—"}, MemoryTotal: Metric{Value: "—"}, Temperature: Metric{Value: "—"}, Power: Metric{Value: "—"}}
			continue
		}
		if current == nil {
			return nil, errors.New("no Intel device section found")
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		switch {
		case strings.Contains(key, "gpu utilization"):
			current.Utilization = numeric(strings.TrimSuffix(value, "%"), "%")
		case strings.Contains(key, "memory used"):
			current.MemoryUsed = intelMemory(value)
		case strings.Contains(key, "memory total"):
			current.MemoryTotal = intelMemory(value)
		case strings.Contains(key, "gpu temperature"):
			current.Temperature = numeric(strings.TrimSuffix(value, "C"), "°C")
		case strings.Contains(key, "gpu power"):
			current.Power = numeric(strings.TrimSuffix(value, "W"), "W")
		}
	}
	if current != nil {
		devices = append(devices, *current)
	}
	if len(devices) == 0 {
		return nil, errors.New("no Intel devices found")
	}
	return devices, nil
}
func intelMemory(value string) Metric {
	value = strings.TrimSpace(value)
	for _, suffix := range []string{" MiB", " MB"} {
		if strings.HasSuffix(value, suffix) {
			return numeric(strings.TrimSuffix(value, suffix), "MiB")
		}
	}
	return Metric{Value: "—", Reason: "unsupported memory unit"}
}
func ParseIntel(data string) ([]Device, error) {
	if strings.TrimSpace(data) == "" {
		return nil, errors.New("empty Intel discovery output")
	}
	var payload any
	if err := json.Unmarshal([]byte(data), &payload); err != nil {
		return nil, err
	}
	root, ok := payload.(map[string]any)
	if !ok {
		return nil, errors.New("no device list in discovery output")
	}
	var raw []any
	for _, key := range []string{"device_list", "devices", "device_info", "device"} {
		if value, exists := root[key]; exists {
			if list, ok := value.([]any); ok {
				raw = list
				break
			}
			if single, ok := value.(map[string]any); ok {
				raw = []any{single}
				break
			}
		}
	}
	if raw == nil {
		return nil, errors.New("no device list in discovery output")
	}
	devices := make([]Device, 0, len(raw))
	for index, item := range raw {
		value, ok := item.(map[string]any)
		if !ok {
			continue
		}
		devices = append(devices, Device{Vendor: "Intel", Index: index, Model: firstString(value, "device_name", "name", "product_name", "device"), Utilization: firstMetric(value, "%", "gpu_util", "utilization", "render_util"), MemoryUsed: firstMetric(value, "MiB", "memory_used", "mem_used"), MemoryTotal: firstMetric(value, "MiB", "memory_total", "mem_total"), Temperature: firstMetric(value, "°C", "temperature", "gpu_temp"), Power: firstMetric(value, "W", "power", "power_usage")})
	}
	return devices, nil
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
