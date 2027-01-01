package gpu

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"reflect"
	"strings"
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
	runner := recordingRunner{outputs: map[string][]byte{"nvidia-smi": []byte("0, RTX, 40, 100, 200, 60, 80"), "xpu-smi": []byte("Device 0: Intel Arc\nGPU Utilization: 22%\n")}, args: map[string][]string{}}
	collector := NewCollector(runner, time.Second)
	snapshot := collector.Collect(context.Background())
	if len(snapshot.Devices) != 2 || runner.args["xpu-smi"][0] != "-d" {
		t.Fatalf("snapshot=%#v args=%#v", snapshot, runner.args)
	}
}

func TestCollectorKeepsAvailableVendorWhenOtherCommandMissing(t *testing.T) {
	collector := NewCollector(fakeRunner{outputs: map[string][]byte{"nvidia-smi": []byte("0, RTX, 40, 100, 200, 60, 80")}, errors: map[string]error{"xpu-smi": exec.ErrNotFound}}, time.Second)
	snapshot := collector.Collect(context.Background())
	if len(snapshot.Devices) != 1 || snapshot.Devices[0].Vendor != "NVIDIA" || len(snapshot.Errors) != 1 {
		t.Fatalf("unexpected snapshot: %#v", snapshot)
	}
}

func TestCollectorReturnsCopyOfPublishedSnapshot(t *testing.T) {
	collector := NewCollector(fakeRunner{outputs: map[string][]byte{"nvidia-smi": []byte("0, RTX, 40, 100, 200, 60, 80")}, errors: map[string]error{"xpu-smi": errors.New("missing")}}, time.Second)
	collector.Collect(context.Background())
	got := collector.Latest()
	got.Devices = nil
	if reflect.DeepEqual(collector.Latest().Devices, got.Devices) {
		t.Fatal("Latest exposed mutable collector state")
	}
}

func TestCollectorReturnsEmptyListsWithoutDevices(t *testing.T) {
	collector := NewCollector(fakeRunner{errors: map[string]error{"nvidia-smi": exec.ErrNotFound, "xpu-smi": exec.ErrNotFound}}, time.Second)
	collector.Collect(context.Background())
	body, err := json.Marshal(collector.Latest())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"devices":[]`) {
		t.Fatalf("devices should be an empty list: %s", body)
	}
	body, err = json.Marshal(NewCollector(fakeRunner{outputs: map[string][]byte{"nvidia-smi": []byte("0, RTX, 40, 100, 200, 60, 80"), "xpu-smi": []byte("Device 0: Intel Arc\n")}}, time.Second).Collect(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"errors":[]`) {
		t.Fatalf("errors should be an empty list: %s", body)
	}
}

func TestCollectorUsesNVIDIAIndexField(t *testing.T) {
	runner := recordingRunner{outputs: map[string][]byte{"nvidia-smi": []byte("2, RTX A, 40, 100, 200, 60, 80\n5, RTX B, 1, 2, 3, 4, [N/A]\n")}, args: map[string][]string{}}
	snapshot := NewCollector(runner, time.Second).Collect(context.Background())
	if len(snapshot.Devices) != 2 {
		t.Fatalf("snapshot=%#v", snapshot)
	}
	if !strings.HasPrefix(runner.args["nvidia-smi"][0], "--query-gpu=index,name,") {
		t.Fatalf("query args = %#v", runner.args["nvidia-smi"])
	}
	if got := []int{snapshot.Devices[0].Index, snapshot.Devices[1].Index}; !reflect.DeepEqual(got, []int{2, 5}) {
		t.Fatalf("indexes = %v", got)
	}
	if snapshot.Devices[1].Model != "RTX B" || snapshot.Devices[1].Power.Value != "—" {
		t.Fatalf("unexpected device: %#v", snapshot.Devices[1])
	}
}

func TestCollectorReportsInvalidNVIDIAIndex(t *testing.T) {
	collector := NewCollector(fakeRunner{outputs: map[string][]byte{"nvidia-smi": []byte("x, RTX, 40, 100, 200, 60, 80\n1, RTX, 40, 100, 200, 60, 80\n")}, errors: map[string]error{"xpu-smi": exec.ErrNotFound}}, time.Second)
	snapshot := collector.Collect(context.Background())
	if len(snapshot.Devices) != 1 || snapshot.Devices[0].Index != 1 {
		t.Fatalf("devices = %#v", snapshot.Devices)
	}
	if !containsError(snapshot.Errors, `invalid index "x"`) {
		t.Fatalf("errors = %#v", snapshot.Errors)
	}
}

func TestCollectorIncludesCommandStderr(t *testing.T) {
	exitErr := &exec.ExitError{Stderr: []byte("NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver.\n")}
	collector := NewCollector(fakeRunner{errors: map[string]error{"nvidia-smi": exitErr, "xpu-smi": exec.ErrNotFound}}, time.Second)
	snapshot := collector.Collect(context.Background())
	if !containsError(snapshot.Errors, "nvidia-smi: ") || !containsError(snapshot.Errors, "couldn't communicate with the NVIDIA driver.") {
		t.Fatalf("errors = %#v", snapshot.Errors)
	}
	if containsError(snapshot.Errors, "driver.\n") {
		t.Fatalf("stderr should be trimmed: %#v", snapshot.Errors)
	}
}

func containsError(errors []string, want string) bool {
	for _, err := range errors {
		if strings.Contains(err, want) {
			return true
		}
	}
	return false
}
