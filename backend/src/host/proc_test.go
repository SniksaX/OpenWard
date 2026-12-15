package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	return root
}

func procFixture() map[string]string {
	return map[string]string{
		"meminfo":                              "MemTotal:       1000 kB\nMemFree:         100 kB\nMemAvailable:    400 kB\nSwapTotal:       200 kB\nSwapFree:        150 kB\nHugePages_Total:   0\n",
		"loadavg":                              "0.50 0.25 0.10 1/100 1234\n",
		"stat":                                 "cpu  100 0 50 200 25 0 0 5 0 0\ncpu0 50 0 25 100 10 0 0 2 0 0\nbtime 1699998765\n",
		"uptime":                               "1234.50 2000.00\n",
		"sys/fs/file-nr":                       "1234\t0\t5678\n",
		"sys/net/netfilter/nf_conntrack_count": "100\n",
		"sys/net/netfilter/nf_conntrack_max":   "200\n",
		"net/dev":                              "Inter-|   Receive                                                |  Transmit\n face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n    lo: 1000 10 0 0 0 0 0 0 1000 10 0 0 0 0 0 0\n  wg0: 500 5 1 2 0 0 0 0 600 6 3 4 0 0 0 0\n  ens3: 700 7 0 0 0 0 0 0 800 8 0 1 0 0 0 0\n",
	}
}

func TestParseMeminfo(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    memoryStats
		wantErr bool
	}{
		{name: "valid", input: "MemTotal: 1000 kB\nMemAvailable: 400 kB\nSwapTotal: 200 kB\nSwapFree: 150 kB\n", want: memoryStats{TotalBytes: 1024000, AvailableBytes: 409600, SwapUsedBytes: 51200}},
		{name: "no swap", input: "MemTotal: 1000 kB\nMemAvailable: 400 kB\n", want: memoryStats{TotalBytes: 1024000, AvailableBytes: 409600}},
		{name: "missing total", input: "MemAvailable: 400 kB\n", wantErr: true},
		{name: "missing available", input: "MemTotal: 1000 kB\n", wantErr: true},
		{name: "malformed value", input: "MemTotal: lots kB\nMemAvailable: 400 kB\n", wantErr: true},
		{name: "empty", input: "", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseMeminfo([]byte(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatal("parseMeminfo() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseMeminfo() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("parseMeminfo() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestParseLoadavg(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    loadAverages
		wantErr bool
	}{
		{name: "valid", input: "0.50 0.25 0.10 1/100 1234\n", want: loadAverages{Load1: 0.5, Load5: 0.25, Load15: 0.1}},
		{name: "too few", input: "0.50 0.25\n", wantErr: true},
		{name: "malformed", input: "x 0.25 0.10 1/100 1234\n", wantErr: true},
		{name: "empty", input: "", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseLoadavg([]byte(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatal("parseLoadavg() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseLoadavg() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("parseLoadavg() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestParseCPUStat(t *testing.T) {
	valid := "cpu  100 0 50 200 25 0 0 5 0 0\ncpu0 50 0 25 100 10 0 0 2 0 0\n"
	tests := []struct {
		name    string
		input   string
		want    map[string]float64
		wantErr bool
	}{
		{name: "valid", input: valid, want: map[string]float64{"user": 1, "system": 0.5, "idle": 2, "iowait": 0.25, "steal": 0.05}},
		{name: "no cpu line", input: "cpu0 1 2 3 4 5 6 7 8 9 10\n", wantErr: true},
		{name: "too few fields", input: "cpu  1 2 3 4 5\n", wantErr: true},
		{name: "malformed", input: "cpu  x 0 50 200 25 0 0 5 0 0\n", wantErr: true},
		{name: "empty", input: "", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCPUStat([]byte(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatal("parseCPUStat() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseCPUStat() error = %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("parseCPUStat() = %v, want %v", got, tc.want)
			}
			for mode, want := range tc.want {
				if got[mode] != want {
					t.Fatalf("mode %q = %v, want %v", mode, got[mode], want)
				}
			}
		})
	}
}

func TestParseBootTime(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    int64
		wantErr bool
	}{
		{name: "valid", input: "cpu  1 0 0 1 0 0 0 0 0 0\nbtime 1699998765\n", want: 1699998765},
		{name: "missing", input: "cpu  1 0 0 1 0 0 0 0 0 0\n", wantErr: true},
		{name: "malformed number", input: "btime not-a-number\n", wantErr: true},
		{name: "malformed float", input: "btime 1699998765.5\n", wantErr: true},
		{name: "missing value", input: "btime\n", wantErr: true},
		{name: "non-positive", input: "btime 0\n", wantErr: true},
		{name: "extra field", input: "btime 1699998765 extra\n", wantErr: true},
		{name: "empty", input: "", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseBootTime([]byte(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatal("parseBootTime() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseBootTime() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("parseBootTime() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseUptime(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    float64
		wantErr bool
	}{
		{name: "valid", input: "1234.50 2000.00\n", want: 1234.5},
		{name: "empty", input: "", wantErr: true},
		{name: "malformed", input: "soon 2000\n", wantErr: true},
		{name: "negative", input: "-5 1\n", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseUptime([]byte(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatal("parseUptime() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseUptime() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("parseUptime() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseFileNR(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    fileNR
		wantErr bool
	}{
		{name: "valid", input: "1234\t0\t5678\n", want: fileNR{Allocated: 1234, Max: 5678}},
		{name: "too few", input: "1234 0\n", wantErr: true},
		{name: "malformed", input: "lots 0 5678\n", wantErr: true},
		{name: "empty", input: "", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseFileNR([]byte(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatal("parseFileNR() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseFileNR() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("parseFileNR() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestParseUintLine(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    uint64
		wantErr bool
	}{
		{name: "valid", input: "100\n", want: 100},
		{name: "empty", input: " \n", wantErr: true},
		{name: "malformed", input: "lots\n", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseUintLine([]byte(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatal("parseUintLine() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseUintLine() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("parseUintLine() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseNetDev(t *testing.T) {
	header := "Inter-|   Receive                                                |  Transmit\n face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n"
	tests := []struct {
		name       string
		input      string
		interfaces []string
		want       []nicStats
		wantErr    bool
	}{
		{
			name:       "selected interfaces only",
			input:      header + "    lo: 1000 10 0 0 0 0 0 0 1000 10 0 0 0 0 0 0\n  wg0: 500 5 1 2 0 0 0 0 600 6 3 4 0 0 0 0\n  ens3: 700 7 0 0 0 0 0 0 800 8 0 1 0 0 0 0\n",
			interfaces: []string{"wg0", "ens3"},
			want: []nicStats{
				{Iface: "wg0", RxBytes: 500, TxBytes: 600, RxErrors: 1, TxErrors: 3, RxDropped: 2, TxDropped: 4},
				{Iface: "ens3", RxBytes: 700, TxBytes: 800, RxErrors: 0, TxErrors: 0, RxDropped: 0, TxDropped: 1},
			},
		},
		{
			name:       "misconfigured interface line is ignored",
			input:      header + "  wg0: 500 5 1 2 0 0 0 0 600 6 3 4 0 0 0 0\n  odd: not numbers\n",
			interfaces: []string{"wg0", "ens3"},
			want:       []nicStats{{Iface: "wg0", RxBytes: 500, TxBytes: 600, RxErrors: 1, TxErrors: 3, RxDropped: 2, TxDropped: 4}},
		},
		{
			name:       "short allowed interface line errors",
			input:      header + "  wg0: 500 5 1\n",
			interfaces: []string{"wg0"},
			wantErr:    true,
		},
		{
			name:       "missing interface is omitted",
			input:      header + "    lo: 1000 10 0 0 0 0 0 0 1000 10 0 0 0 0 0 0\n",
			interfaces: []string{"wg0"},
			want:       []nicStats{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseNetDev([]byte(tc.input), tc.interfaces)
			if tc.wantErr {
				if err == nil {
					t.Fatal("parseNetDev() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseNetDev() error = %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("parseNetDev() = %+v, want %+v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("parseNetDev()[%d] = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestDefaultInterfaces(t *testing.T) {
	tests := []struct {
		name   string
		egress string
		want   []string
	}{
		{name: "default egress", egress: "", want: []string{"wg0", "ens3"}},
		{name: "custom egress", egress: "eth0", want: []string{"wg0", "eth0"}},
		{name: "egress same as wg0", egress: "wg0", want: []string{"wg0"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("WG_EGRESS_IFACE", tc.egress)
			got := DefaultInterfaces()
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("DefaultInterfaces() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestProcCollectorSuccess(t *testing.T) {
	root := writeFiles(t, procFixture())
	collector := NewProcCollector(ProcOptions{
		ProcRoot:   root,
		Interfaces: []string{"wg0", "ens3"},
		Now:        func() time.Time { return time.Unix(1700000000, 0) },
	})

	expected := `# HELP openward_host_boot_time_seconds Host boot time as a Unix timestamp in seconds.
# TYPE openward_host_boot_time_seconds gauge
openward_host_boot_time_seconds 1.699998765e+09
# HELP openward_host_conntrack_entries Current conntrack entries.
# TYPE openward_host_conntrack_entries gauge
openward_host_conntrack_entries 100
# HELP openward_host_conntrack_max Maximum conntrack entries.
# TYPE openward_host_conntrack_max gauge
openward_host_conntrack_max 200
# HELP openward_host_cpu_seconds_total Host CPU time in seconds per mode.
# TYPE openward_host_cpu_seconds_total counter
openward_host_cpu_seconds_total{mode="idle"} 2
openward_host_cpu_seconds_total{mode="iowait"} 0.25
openward_host_cpu_seconds_total{mode="steal"} 0.05
openward_host_cpu_seconds_total{mode="system"} 0.5
openward_host_cpu_seconds_total{mode="user"} 1
# HELP openward_host_fds_allocated Allocated file descriptors.
# TYPE openward_host_fds_allocated gauge
openward_host_fds_allocated 1234
# HELP openward_host_fds_max Maximum file descriptors.
# TYPE openward_host_fds_max gauge
openward_host_fds_max 5678
# HELP openward_host_load1 One minute load average.
# TYPE openward_host_load1 gauge
openward_host_load1 0.5
# HELP openward_host_load15 Fifteen minute load average.
# TYPE openward_host_load15 gauge
openward_host_load15 0.1
# HELP openward_host_load5 Five minute load average.
# TYPE openward_host_load5 gauge
openward_host_load5 0.25
# HELP openward_host_memory_available_bytes Available host memory in bytes.
# TYPE openward_host_memory_available_bytes gauge
openward_host_memory_available_bytes 409600
# HELP openward_host_memory_total_bytes Total host memory in bytes.
# TYPE openward_host_memory_total_bytes gauge
openward_host_memory_total_bytes 1.024e+06
# HELP openward_host_nic_receive_bytes_total Bytes received on a host network interface.
# TYPE openward_host_nic_receive_bytes_total counter
openward_host_nic_receive_bytes_total{iface="ens3"} 700
openward_host_nic_receive_bytes_total{iface="wg0"} 500
# HELP openward_host_nic_receive_dropped_total Receive drops on a host network interface.
# TYPE openward_host_nic_receive_dropped_total counter
openward_host_nic_receive_dropped_total{iface="ens3"} 0
openward_host_nic_receive_dropped_total{iface="wg0"} 2
# HELP openward_host_nic_receive_errors_total Receive errors on a host network interface.
# TYPE openward_host_nic_receive_errors_total counter
openward_host_nic_receive_errors_total{iface="ens3"} 0
openward_host_nic_receive_errors_total{iface="wg0"} 1
# HELP openward_host_nic_transmit_bytes_total Bytes transmitted on a host network interface.
# TYPE openward_host_nic_transmit_bytes_total counter
openward_host_nic_transmit_bytes_total{iface="ens3"} 800
openward_host_nic_transmit_bytes_total{iface="wg0"} 600
# HELP openward_host_nic_transmit_dropped_total Transmit drops on a host network interface.
# TYPE openward_host_nic_transmit_dropped_total counter
openward_host_nic_transmit_dropped_total{iface="ens3"} 1
openward_host_nic_transmit_dropped_total{iface="wg0"} 4
# HELP openward_host_nic_transmit_errors_total Transmit errors on a host network interface.
# TYPE openward_host_nic_transmit_errors_total counter
openward_host_nic_transmit_errors_total{iface="ens3"} 0
openward_host_nic_transmit_errors_total{iface="wg0"} 3
# HELP openward_host_scrape_success Whether the last /proc host scrape succeeded.
# TYPE openward_host_scrape_success gauge
openward_host_scrape_success 1
# HELP openward_host_swap_used_bytes Used host swap in bytes.
# TYPE openward_host_swap_used_bytes gauge
openward_host_swap_used_bytes 51200
# HELP openward_host_uptime_seconds Host uptime in seconds.
# TYPE openward_host_uptime_seconds gauge
openward_host_uptime_seconds 1234.5
`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(expected)); err != nil {
		t.Fatalf("unexpected metrics:\n%v", err)
	}
}

func TestProcCollectorMissingEverything(t *testing.T) {
	collector := NewProcCollector(ProcOptions{ProcRoot: t.TempDir()})
	expected := `# HELP openward_host_scrape_success Whether the last /proc host scrape succeeded.
# TYPE openward_host_scrape_success gauge
openward_host_scrape_success 0
`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(expected)); err != nil {
		t.Fatalf("unexpected metrics:\n%v", err)
	}
}

func TestProcCollectorMissingBootTimeFailsScrape(t *testing.T) {
	files := procFixture()
	files["stat"] = "cpu  100 0 50 200 25 0 0 5 0 0\ncpu0 50 0 25 100 10 0 0 2 0 0\n"
	root := writeFiles(t, files)
	collector := NewProcCollector(ProcOptions{ProcRoot: root, Interfaces: []string{"wg0", "ens3"}})

	families := gatherCollector(t, collector)
	if _, ok := families["openward_host_boot_time_seconds"]; ok {
		t.Fatal("boot time metric must be omitted when btime is missing")
	}
	if got := families["openward_host_scrape_success"].GetMetric()[0].GetGauge().GetValue(); got != 0 {
		t.Fatalf("scrape success = %v, want 0", got)
	}
	if _, ok := families["openward_host_uptime_seconds"]; !ok {
		t.Fatal("uptime metric should still be emitted when btime is missing")
	}
}

func TestProcCollectorMalformedBootTimeFailsScrape(t *testing.T) {
	files := procFixture()
	files["stat"] = "cpu  100 0 50 200 25 0 0 5 0 0\ncpu0 50 0 25 100 10 0 0 2 0 0\nbtime not-a-number\n"
	root := writeFiles(t, files)
	collector := NewProcCollector(ProcOptions{ProcRoot: root, Interfaces: []string{"wg0", "ens3"}})

	families := gatherCollector(t, collector)
	if _, ok := families["openward_host_boot_time_seconds"]; ok {
		t.Fatal("boot time metric must be omitted when btime is malformed")
	}
	if got := families["openward_host_scrape_success"].GetMetric()[0].GetGauge().GetValue(); got != 0 {
		t.Fatalf("scrape success = %v, want 0", got)
	}
}

func TestProcCollectorBootTimeIgnoresClockAndUptime(t *testing.T) {
	files := procFixture()
	root := writeFiles(t, files)
	// The clock and uptime would give 1699998765.5; the integer btime is used.
	collector := NewProcCollector(ProcOptions{
		ProcRoot:   root,
		Interfaces: []string{"wg0", "ens3"},
		Now:        func() time.Time { return time.Unix(1700000000, 0) },
	})
	families := gatherCollector(t, collector)
	metric := families["openward_host_boot_time_seconds"].GetMetric()
	if len(metric) != 1 || metric[0].GetGauge().GetValue() != 1699998765 {
		t.Fatalf("boot time = %v, want 1699998765 from btime", metric)
	}
}

func TestProcCollectorConntrackAbsentIsNotFailure(t *testing.T) {
	files := procFixture()
	delete(files, "sys/net/netfilter/nf_conntrack_count")
	delete(files, "sys/net/netfilter/nf_conntrack_max")
	root := writeFiles(t, files)
	collector := NewProcCollector(ProcOptions{ProcRoot: root, Interfaces: []string{"wg0", "ens3"}})

	families := gatherCollector(t, collector)
	if _, ok := families["openward_host_conntrack_entries"]; ok {
		t.Fatal("conntrack metrics must be omitted when the files are absent")
	}
	if got := families["openward_host_scrape_success"].GetMetric()[0].GetGauge().GetValue(); got != 1 {
		t.Fatalf("scrape success = %v, want 1", got)
	}
}

func TestProcCollectorMalformedConntrackFailsScrape(t *testing.T) {
	files := procFixture()
	files["sys/net/netfilter/nf_conntrack_count"] = "not-a-number\n"
	root := writeFiles(t, files)
	collector := NewProcCollector(ProcOptions{ProcRoot: root, Interfaces: []string{"wg0", "ens3"}})

	families := gatherCollector(t, collector)
	if _, ok := families["openward_host_conntrack_entries"]; ok {
		t.Fatal("conntrack metrics must be omitted when parsing fails")
	}
	if got := families["openward_host_scrape_success"].GetMetric()[0].GetGauge().GetValue(); got != 0 {
		t.Fatalf("scrape success = %v, want 0", got)
	}
}

func TestProcCollectorMissingNICIsOmitted(t *testing.T) {
	files := procFixture()
	files["net/dev"] = "Inter-|   Receive                                                |  Transmit\n face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n    lo: 1000 10 0 0 0 0 0 0 1000 10 0 0 0 0 0 0\n"
	root := writeFiles(t, files)
	collector := NewProcCollector(ProcOptions{ProcRoot: root, Interfaces: []string{"wg0", "ens3"}})

	families := gatherCollector(t, collector)
	if _, ok := families["openward_host_nic_receive_bytes_total"]; ok {
		t.Fatal("NIC metrics must be omitted when the interfaces are absent")
	}
	if got := families["openward_host_scrape_success"].GetMetric()[0].GetGauge().GetValue(); got != 1 {
		t.Fatalf("scrape success = %v, want 1", got)
	}
}

func gatherCollector(t *testing.T, collector prometheus.Collector) map[string]*dto.MetricFamily {
	t.Helper()
	registry := prometheus.NewRegistry()
	if err := registry.Register(collector); err != nil {
		t.Fatalf("register: %v", err)
	}
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	out := make(map[string]*dto.MetricFamily, len(families))
	for _, family := range families {
		out[family.GetName()] = family
	}
	return out
}
