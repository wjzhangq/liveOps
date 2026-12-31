package gpu

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"testing"
	"time"
)

type fakeRunner struct {
	outputs map[string][]byte
	errors  map[string]error
}

func (f fakeRunner) Run(_ context.Context, name string, _ ...string) ([]byte, error) {
	return f.outputs[name], f.errors[name]
}

type recordingRunner struct {
	outputs map[string][]byte
	args    map[string][]string
}

func (r recordingRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	r.args[name] = args
	return r.outputs[name], nil
}

func TestParseIntelJSON(t *testing.T) {
	devices, err := ParseIntel(`{"device_list":[{"device_name":"Intel Arc","gpu_util":42,"mem_used":1024}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Model != "Intel Arc" || devices[0].Utilization.Value != "42" || devices[0].MemoryTotal.Value != "—" {
		t.Fatalf("unexpected devices: %#v", devices)
	}
}

func TestParseIntelCLIText(t *testing.T) {
	devices, err := parseIntelText("Device 0: Intel Data Center GPU Max\nGPU Utilization: 42%\nGPU Memory Used: 1024 MiB\nGPU Memory Total: 8192 MiB\nGPU Temperature: 55 C\nGPU Power: 120 W\n")
	if err != nil || len(devices) != 1 {
		t.Fatalf("parseIntelText() = %#v, %v", devices, err)
	}
	if devices[0].Model != "Intel Data Center GPU Max" || devices[0].MemoryTotal.Value != "8192" || devices[0].Power.Value != "120" {
		t.Fatalf("unexpected Intel device: %#v", devices[0])
	}
}

func TestCollectorUsesIntelCommandAndKeepsNVIDIA(t *testing.T) {
	runner := recordingRunner{outputs: map[string][]byte{"nvidia-smi": []byte("RTX, 40, 100, 200, 60, 80"), "xpu-smi": []byte("Device 0: Intel Arc\nGPU Utilization: 22%\n")}, args: map[string][]string{}}
	collector := NewCollector(runner, time.Second)
	snapshot := collector.Collect(context.Background())
	if len(snapshot.Devices) != 2 || runner.args["xpu-smi"][0] != "-d" {
		t.Fatalf("snapshot=%#v args=%#v", snapshot, runner.args)
	}
}

func TestCollectorKeepsAvailableVendorWhenOtherCommandMissing(t *testing.T) {
	collector := NewCollector(fakeRunner{outputs: map[string][]byte{"nvidia-smi": []byte("RTX, 40, 100, 200, 60, 80")}, errors: map[string]error{"xpu-smi": exec.ErrNotFound}}, time.Second)
	snapshot := collector.Collect(context.Background())
	if len(snapshot.Devices) != 1 || snapshot.Devices[0].Vendor != "NVIDIA" || len(snapshot.Errors) != 1 {
		t.Fatalf("unexpected snapshot: %#v", snapshot)
	}
}

func TestCollectorReturnsCopyOfPublishedSnapshot(t *testing.T) {
	collector := NewCollector(fakeRunner{outputs: map[string][]byte{"nvidia-smi": []byte("RTX, 40, 100, 200, 60, 80")}, errors: map[string]error{"xpu-smi": errors.New("missing")}}, time.Second)
	collector.Collect(context.Background())
	got := collector.Latest()
	got.Devices = nil
	if reflect.DeepEqual(collector.Latest().Devices, got.Devices) {
		t.Fatal("Latest exposed mutable collector state")
	}
}
