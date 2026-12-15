// Package host exposes read-only Prometheus collectors for host resources,
// service state and WireGuard configuration state.
package host

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

const (
	// DefaultProcRoot is the default /proc mount point.
	DefaultProcRoot = "/proc"
	// procFileLimit bounds one /proc file read.
	procFileLimit = 1 << 20
	// userHZ is the Linux USER_HZ used to convert /proc/stat ticks to seconds.
	userHZ = 100.0
	// defaultEgressIface matches the default used by wg0.conf generation.
	defaultEgressIface = "ens3"
)

var cpuModes = []string{"user", "system", "iowait", "idle", "steal"}

// ProcOptions configures the /proc collector.
type ProcOptions struct {
	// ProcRoot defaults to /proc.
	ProcRoot string
	// Interfaces defaults to wg0 and the WireGuard egress interface.
	Interfaces []string
	// Now is retained for compatibility. Boot time is read from the integer
	// btime line of /proc/stat and is never derived from now minus uptime.
	Now func() time.Time
}

// DefaultInterfaces returns wg0 and the egress interface from WG_EGRESS_IFACE,
// using the same default as the wg0.conf generator.
func DefaultInterfaces() []string {
	egress := strings.TrimSpace(os.Getenv("WG_EGRESS_IFACE"))
	if egress == "" {
		egress = defaultEgressIface
	}
	if egress == "wg0" {
		return []string{"wg0"}
	}
	return []string{"wg0", egress}
}

// ProcCollector reads host counters from /proc on every scrape.
type ProcCollector struct {
	procRoot   string
	interfaces []string
	now        func() time.Time

	memoryTotal       *prometheus.Desc
	memoryAvailable   *prometheus.Desc
	swapUsed          *prometheus.Desc
	load1             *prometheus.Desc
	load5             *prometheus.Desc
	load15            *prometheus.Desc
	cpuSeconds        *prometheus.Desc
	uptime            *prometheus.Desc
	bootTime          *prometheus.Desc
	conntrackEntries  *prometheus.Desc
	conntrackMax      *prometheus.Desc
	fdsAllocated      *prometheus.Desc
	fdsMax            *prometheus.Desc
	nicReceiveBytes   *prometheus.Desc
	nicTransmitBytes  *prometheus.Desc
	nicReceiveErrors  *prometheus.Desc
	nicTransmitErrors *prometheus.Desc
	nicReceiveDrops   *prometheus.Desc
	nicTransmitDrops  *prometheus.Desc
	success           *prometheus.Desc
}

// NewProcCollector builds the /proc collector.
func NewProcCollector(options ProcOptions) *ProcCollector {
	procRoot := options.ProcRoot
	if procRoot == "" {
		procRoot = DefaultProcRoot
	}
	interfaces := options.Interfaces
	if interfaces == nil {
		interfaces = DefaultInterfaces()
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	return &ProcCollector{
		procRoot:   procRoot,
		interfaces: dedupeStrings(interfaces),
		now:        now,
		memoryTotal: prometheus.NewDesc(
			"openward_host_memory_total_bytes",
			"Total host memory in bytes.",
			nil, nil,
		),
		memoryAvailable: prometheus.NewDesc(
			"openward_host_memory_available_bytes",
			"Available host memory in bytes.",
			nil, nil,
		),
		swapUsed: prometheus.NewDesc(
			"openward_host_swap_used_bytes",
			"Used host swap in bytes.",
			nil, nil,
		),
		load1: prometheus.NewDesc(
			"openward_host_load1",
			"One minute load average.",
			nil, nil,
		),
		load5: prometheus.NewDesc(
			"openward_host_load5",
			"Five minute load average.",
			nil, nil,
		),
		load15: prometheus.NewDesc(
			"openward_host_load15",
			"Fifteen minute load average.",
			nil, nil,
		),
		cpuSeconds: prometheus.NewDesc(
			"openward_host_cpu_seconds_total",
			"Host CPU time in seconds per mode.",
			[]string{"mode"}, nil,
		),
		uptime: prometheus.NewDesc(
			"openward_host_uptime_seconds",
			"Host uptime in seconds.",
			nil, nil,
		),
		bootTime: prometheus.NewDesc(
			"openward_host_boot_time_seconds",
			"Host boot time as a Unix timestamp in seconds.",
			nil, nil,
		),
		conntrackEntries: prometheus.NewDesc(
			"openward_host_conntrack_entries",
			"Current conntrack entries.",
			nil, nil,
		),
		conntrackMax: prometheus.NewDesc(
			"openward_host_conntrack_max",
			"Maximum conntrack entries.",
			nil, nil,
		),
		fdsAllocated: prometheus.NewDesc(
			"openward_host_fds_allocated",
			"Allocated file descriptors.",
			nil, nil,
		),
		fdsMax: prometheus.NewDesc(
			"openward_host_fds_max",
			"Maximum file descriptors.",
			nil, nil,
		),
		nicReceiveBytes: prometheus.NewDesc(
			"openward_host_nic_receive_bytes_total",
			"Bytes received on a host network interface.",
			[]string{"iface"}, nil,
		),
		nicTransmitBytes: prometheus.NewDesc(
			"openward_host_nic_transmit_bytes_total",
			"Bytes transmitted on a host network interface.",
			[]string{"iface"}, nil,
		),
		nicReceiveErrors: prometheus.NewDesc(
			"openward_host_nic_receive_errors_total",
			"Receive errors on a host network interface.",
			[]string{"iface"}, nil,
		),
		nicTransmitErrors: prometheus.NewDesc(
			"openward_host_nic_transmit_errors_total",
			"Transmit errors on a host network interface.",
			[]string{"iface"}, nil,
		),
		nicReceiveDrops: prometheus.NewDesc(
			"openward_host_nic_receive_dropped_total",
			"Receive drops on a host network interface.",
			[]string{"iface"}, nil,
		),
		nicTransmitDrops: prometheus.NewDesc(
			"openward_host_nic_transmit_dropped_total",
			"Transmit drops on a host network interface.",
			[]string{"iface"}, nil,
		),
		success: prometheus.NewDesc(
			"openward_host_scrape_success",
			"Whether the last /proc host scrape succeeded.",
			nil, nil,
		),
	}
}

// Describe implements prometheus.Collector.
func (c *ProcCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.memoryTotal
	ch <- c.memoryAvailable
	ch <- c.swapUsed
	ch <- c.load1
	ch <- c.load5
	ch <- c.load15
	ch <- c.cpuSeconds
	ch <- c.uptime
	ch <- c.bootTime
	ch <- c.conntrackEntries
	ch <- c.conntrackMax
	ch <- c.fdsAllocated
	ch <- c.fdsMax
	ch <- c.nicReceiveBytes
	ch <- c.nicTransmitBytes
	ch <- c.nicReceiveErrors
	ch <- c.nicTransmitErrors
	ch <- c.nicReceiveDrops
	ch <- c.nicTransmitDrops
	ch <- c.success
}

// Collect implements prometheus.Collector.
func (c *ProcCollector) Collect(ch chan<- prometheus.Metric) {
	success := 1.0

	if data, err := c.read("meminfo"); err != nil {
		success = 0
	} else if memory, err := parseMeminfo(data); err != nil {
		success = 0
	} else {
		ch <- prometheus.MustNewConstMetric(c.memoryTotal, prometheus.GaugeValue, float64(memory.TotalBytes))
		ch <- prometheus.MustNewConstMetric(c.memoryAvailable, prometheus.GaugeValue, float64(memory.AvailableBytes))
		ch <- prometheus.MustNewConstMetric(c.swapUsed, prometheus.GaugeValue, float64(memory.SwapUsedBytes))
	}

	if data, err := c.read("loadavg"); err != nil {
		success = 0
	} else if loads, err := parseLoadavg(data); err != nil {
		success = 0
	} else {
		ch <- prometheus.MustNewConstMetric(c.load1, prometheus.GaugeValue, loads.Load1)
		ch <- prometheus.MustNewConstMetric(c.load5, prometheus.GaugeValue, loads.Load5)
		ch <- prometheus.MustNewConstMetric(c.load15, prometheus.GaugeValue, loads.Load15)
	}

	if data, err := c.read("stat"); err != nil {
		success = 0
	} else {
		if cpu, err := parseCPUStat(data); err != nil {
			success = 0
		} else {
			for _, mode := range cpuModes {
				ch <- prometheus.MustNewConstMetric(c.cpuSeconds, prometheus.CounterValue, cpu[mode], mode)
			}
		}
		if boot, err := parseBootTime(data); err != nil {
			// No fallback to now minus uptime: a missing or malformed btime
			// fails the scrape and omits the boot time metric.
			success = 0
		} else {
			ch <- prometheus.MustNewConstMetric(c.bootTime, prometheus.GaugeValue, float64(boot))
		}
	}

	if data, err := c.read("uptime"); err != nil {
		success = 0
	} else if uptime, err := parseUptime(data); err != nil {
		success = 0
	} else {
		ch <- prometheus.MustNewConstMetric(c.uptime, prometheus.GaugeValue, uptime)
	}

	if data, err := c.read("sys/fs/file-nr"); err != nil {
		success = 0
	} else if fds, err := parseFileNR(data); err != nil {
		success = 0
	} else {
		ch <- prometheus.MustNewConstMetric(c.fdsAllocated, prometheus.GaugeValue, float64(fds.Allocated))
		ch <- prometheus.MustNewConstMetric(c.fdsMax, prometheus.GaugeValue, float64(fds.Max))
	}

	// Conntrack files may be absent; absence is not an error.
	countData, countErr := c.read("sys/net/netfilter/nf_conntrack_count")
	maxData, maxErr := c.read("sys/net/netfilter/nf_conntrack_max")
	switch {
	case errors.Is(countErr, os.ErrNotExist) || errors.Is(maxErr, os.ErrNotExist):
	case countErr != nil || maxErr != nil:
		success = 0
	default:
		count, countParseErr := parseUintLine(countData)
		max, maxParseErr := parseUintLine(maxData)
		if countParseErr != nil || maxParseErr != nil {
			success = 0
		} else {
			ch <- prometheus.MustNewConstMetric(c.conntrackEntries, prometheus.GaugeValue, float64(count))
			ch <- prometheus.MustNewConstMetric(c.conntrackMax, prometheus.GaugeValue, float64(max))
		}
	}

	if data, err := c.read("net/dev"); err != nil {
		success = 0
	} else if nics, err := parseNetDev(data, c.interfaces); err != nil {
		success = 0
	} else {
		for _, nic := range nics {
			ch <- prometheus.MustNewConstMetric(c.nicReceiveBytes, prometheus.CounterValue, float64(nic.RxBytes), nic.Iface)
			ch <- prometheus.MustNewConstMetric(c.nicTransmitBytes, prometheus.CounterValue, float64(nic.TxBytes), nic.Iface)
			ch <- prometheus.MustNewConstMetric(c.nicReceiveErrors, prometheus.CounterValue, float64(nic.RxErrors), nic.Iface)
			ch <- prometheus.MustNewConstMetric(c.nicTransmitErrors, prometheus.CounterValue, float64(nic.TxErrors), nic.Iface)
			ch <- prometheus.MustNewConstMetric(c.nicReceiveDrops, prometheus.CounterValue, float64(nic.RxDropped), nic.Iface)
			ch <- prometheus.MustNewConstMetric(c.nicTransmitDrops, prometheus.CounterValue, float64(nic.TxDropped), nic.Iface)
		}
	}

	if success == 0 {
		ch <- prometheus.MustNewConstMetric(c.success, prometheus.GaugeValue, 0)
		return
	}
	ch <- prometheus.MustNewConstMetric(c.success, prometheus.GaugeValue, 1)
}

func (c *ProcCollector) read(relative string) ([]byte, error) {
	path := filepath.Join(c.procRoot, filepath.FromSlash(relative))
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, procFileLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > procFileLimit {
		return nil, fmt.Errorf("%s: file exceeds %d bytes", relative, procFileLimit)
	}
	return data, nil
}

type memoryStats struct {
	TotalBytes     uint64
	AvailableBytes uint64
	SwapUsedBytes  uint64
}

func parseMeminfo(data []byte) (memoryStats, error) {
	values := make(map[string]uint64, 4)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		key := strings.TrimSuffix(fields[0], ":")
		switch key {
		case "MemTotal", "MemAvailable", "SwapTotal", "SwapFree":
			value, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil {
				return memoryStats{}, fmt.Errorf("meminfo: %s: %w", key, err)
			}
			values[key] = value * 1024
		}
	}
	total, ok := values["MemTotal"]
	if !ok {
		return memoryStats{}, errors.New("meminfo: MemTotal missing")
	}
	available, ok := values["MemAvailable"]
	if !ok {
		return memoryStats{}, errors.New("meminfo: MemAvailable missing")
	}
	swapTotal := values["SwapTotal"]
	swapFree := values["SwapFree"]
	swapUsed := uint64(0)
	if swapTotal > swapFree {
		swapUsed = swapTotal - swapFree
	}
	return memoryStats{
		TotalBytes:     total,
		AvailableBytes: available,
		SwapUsedBytes:  swapUsed,
	}, nil
}

type loadAverages struct {
	Load1  float64
	Load5  float64
	Load15 float64
}

func parseLoadavg(data []byte) (loadAverages, error) {
	fields := strings.Fields(string(data))
	if len(fields) < 3 {
		return loadAverages{}, errors.New("loadavg: too few fields")
	}
	var loads loadAverages
	targets := []*float64{&loads.Load1, &loads.Load5, &loads.Load15}
	for i, target := range targets {
		value, err := strconv.ParseFloat(fields[i], 64)
		if err != nil {
			return loadAverages{}, fmt.Errorf("loadavg: %w", err)
		}
		*target = value
	}
	return loads, nil
}

func parseCPUStat(data []byte) (map[string]float64, error) {
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 9 {
			return nil, errors.New("stat: cpu line has too few fields")
		}
		parse := func(index int) (float64, error) {
			ticks, err := strconv.ParseUint(fields[index], 10, 64)
			if err != nil {
				return 0, fmt.Errorf("stat: %s: %w", fields[0], err)
			}
			return float64(ticks) / userHZ, nil
		}
		user, err := parse(1)
		if err != nil {
			return nil, err
		}
		system, err := parse(3)
		if err != nil {
			return nil, err
		}
		idle, err := parse(4)
		if err != nil {
			return nil, err
		}
		iowait, err := parse(5)
		if err != nil {
			return nil, err
		}
		steal, err := parse(8)
		if err != nil {
			return nil, err
		}
		return map[string]float64{
			"user":   user,
			"system": system,
			"iowait": iowait,
			"idle":   idle,
			"steal":  steal,
		}, nil
	}
	return nil, errors.New("stat: cpu line missing")
}

// parseBootTime reads the integer btime line of /proc/stat. A missing,
// malformed or non-positive value is an error.
func parseBootTime(data []byte) (int64, error) {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "btime" {
			continue
		}
		if len(fields) != 2 {
			return 0, errors.New("stat: btime line is malformed")
		}
		value, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("stat: btime: %w", err)
		}
		if value <= 0 {
			return 0, errors.New("stat: btime must be positive")
		}
		return value, nil
	}
	return 0, errors.New("stat: btime line missing")
}

func parseUptime(data []byte) (float64, error) {
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, errors.New("uptime: empty")
	}
	value, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, fmt.Errorf("uptime: %w", err)
	}
	if value < 0 {
		return 0, errors.New("uptime: negative value")
	}
	return value, nil
}

func parseUintLine(data []byte) (uint64, error) {
	text := strings.TrimSpace(string(data))
	if text == "" {
		return 0, errors.New("empty value")
	}
	value, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("not an unsigned integer: %w", err)
	}
	return value, nil
}

type fileNR struct {
	Allocated uint64
	Max       uint64
}

func parseFileNR(data []byte) (fileNR, error) {
	fields := strings.Fields(string(data))
	if len(fields) < 3 {
		return fileNR{}, errors.New("file-nr: too few fields")
	}
	allocated, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil {
		return fileNR{}, fmt.Errorf("file-nr: allocated: %w", err)
	}
	maximum, err := strconv.ParseUint(fields[2], 10, 64)
	if err != nil {
		return fileNR{}, fmt.Errorf("file-nr: max: %w", err)
	}
	return fileNR{Allocated: allocated, Max: maximum}, nil
}

type nicStats struct {
	Iface     string
	RxBytes   uint64
	TxBytes   uint64
	RxErrors  uint64
	TxErrors  uint64
	RxDropped uint64
	TxDropped uint64
}

func parseNetDev(data []byte, interfaces []string) ([]nicStats, error) {
	allowed := make(map[string]bool, len(interfaces))
	for _, iface := range interfaces {
		allowed[iface] = true
	}
	parsed := make(map[string]nicStats, len(interfaces))
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Inter-") || strings.HasPrefix(line, "face") {
			continue
		}
		colon := strings.Index(line, ":")
		if colon < 0 {
			continue
		}
		iface := strings.TrimSpace(line[:colon])
		if !allowed[iface] {
			continue
		}
		fields := strings.Fields(line[colon+1:])
		if len(fields) < 16 {
			return nil, fmt.Errorf("net/dev: %s: too few fields", iface)
		}
		value := func(index int) (uint64, error) {
			parsedValue, err := strconv.ParseUint(fields[index], 10, 64)
			if err != nil {
				return 0, fmt.Errorf("net/dev: %s: %w", iface, err)
			}
			return parsedValue, nil
		}
		stats := nicStats{Iface: iface}
		var err error
		if stats.RxBytes, err = value(0); err != nil {
			return nil, err
		}
		if stats.RxErrors, err = value(2); err != nil {
			return nil, err
		}
		if stats.RxDropped, err = value(3); err != nil {
			return nil, err
		}
		if stats.TxBytes, err = value(8); err != nil {
			return nil, err
		}
		if stats.TxErrors, err = value(10); err != nil {
			return nil, err
		}
		if stats.TxDropped, err = value(11); err != nil {
			return nil, err
		}
		parsed[iface] = stats
	}
	out := make([]nicStats, 0, len(parsed))
	for _, iface := range interfaces {
		if stats, ok := parsed[iface]; ok {
			out = append(out, stats)
		}
	}
	return out, nil
}

func dedupeStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
