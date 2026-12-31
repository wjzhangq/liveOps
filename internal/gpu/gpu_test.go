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

func TestParseIntel(t *testing.T) {
	devices, err := ParseIntel(`{"device_list":[{"device_name":"Intel Arc","gpu_util":42,"mem_used":1024}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Model != "Intel Arc" || devices[0].Utilization.Value != "42" || devices[0].MemoryTotal.Value != "—" {
		t.Fatalf("unexpected devices: %#v", devices)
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
