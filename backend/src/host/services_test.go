package host

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

type fakeServiceRunner struct {
	mu          sync.Mutex
	results     map[string]error
	calls       [][]string
	hasDeadline bool
}

func (f *fakeServiceRunner) Run(ctx context.Context, argv []string, maxOutput int) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := ctx.Deadline(); ok {
		f.hasDeadline = true
	}
	f.calls = append(f.calls, append([]string(nil), argv...))
	if maxOutput <= 0 {
		return nil, errors.New("missing output cap")
	}
	unit := ""
	if len(argv) == 3 {
		unit = argv[2]
	}
	if err, ok := f.results[unit]; ok {
		return nil, err
	}
	return []byte("active\n"), nil
}

func TestServiceCollectorAllowlist(t *testing.T) {
	if _, err := NewServiceCollector(nil, nil); err == nil {
		t.Fatal("nil runner must be rejected")
	}
	if _, err := NewServiceCollector(&fakeServiceRunner{}, []string{"openward", "evil"}); err == nil {
		t.Fatal("unknown unit must be rejected")
	}
	collector, err := NewServiceCollector(&fakeServiceRunner{}, nil)
	if err != nil {
		t.Fatalf("default units rejected: %v", err)
	}
	if len(collector.units) != len(DefaultServiceUnits) {
		t.Fatalf("default units = %v, want %v", collector.units, DefaultServiceUnits)
	}
	collector, err = NewServiceCollector(&fakeServiceRunner{}, []string{"nginx", "nginx"})
	if err != nil {
		t.Fatalf("duplicate known unit rejected: %v", err)
	}
	if len(collector.units) != 1 {
		t.Fatalf("deduplicated units = %v, want one", collector.units)
	}
}

func TestServiceCollectorCollect(t *testing.T) {
	runner := &fakeServiceRunner{results: map[string]error{
		"nginx": &exec.ExitError{},
	}}
	collector, err := NewServiceCollector(runner, []string{"openward", "nginx", "wg-quick@wg0"})
	if err != nil {
		t.Fatalf("NewServiceCollector: %v", err)
	}
	expected := `# HELP openward_service_scrape_success Whether the last service scrape executed every systemctl command.
# TYPE openward_service_scrape_success gauge
openward_service_scrape_success 1
# HELP openward_service_up Whether an allowlisted systemd unit is active (1) or not (0).
# TYPE openward_service_up gauge
openward_service_up{unit="nginx"} 0
openward_service_up{unit="openward"} 1
openward_service_up{unit="wg-quick@wg0"} 1
`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(expected)); err != nil {
		t.Fatalf("unexpected metrics:\n%v", err)
	}
	if !runner.hasDeadline {
		t.Fatal("systemctl call did not get a timeout context")
	}
	if len(runner.calls) != 3 {
		t.Fatalf("systemctl calls = %d, want 3", len(runner.calls))
	}
	for _, call := range runner.calls {
		if len(call) != 3 || call[0] != "systemctl" || call[1] != "is-active" {
			t.Fatalf("unexpected argv: %v", call)
		}
	}
}

func TestServiceCollectorRunnerFailure(t *testing.T) {
	runner := &fakeServiceRunner{results: map[string]error{
		"openward":     errors.New("exec: systemctl not found"),
		"nginx":        errors.New("exec: systemctl not found"),
		"wg-quick@wg0": errors.New("exec: systemctl not found"),
	}}
	collector, err := NewServiceCollector(runner, []string{"openward", "nginx", "wg-quick@wg0"})
	if err != nil {
		t.Fatalf("NewServiceCollector: %v", err)
	}
	expected := `# HELP openward_service_scrape_success Whether the last service scrape executed every systemctl command.
# TYPE openward_service_scrape_success gauge
openward_service_scrape_success 0
# HELP openward_service_up Whether an allowlisted systemd unit is active (1) or not (0).
# TYPE openward_service_up gauge
openward_service_up{unit="nginx"} 0
openward_service_up{unit="openward"} 0
openward_service_up{unit="wg-quick@wg0"} 0
`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(expected)); err != nil {
		t.Fatalf("unexpected metrics:\n%v", err)
	}
}

func TestServiceCollectorTimeoutConstant(t *testing.T) {
	if ServiceTimeout <= 0 || ServiceTimeout > 10*time.Second {
		t.Fatalf("unexpected ServiceTimeout: %v", ServiceTimeout)
	}
}
