// Package firewall exposes a read-only Prometheus collector for the zone
// FORWARD drop counters installed by the generated wg0.conf.
package firewall

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"openward/src/hostcmd"
)

const (
	// SaveTimeout bounds one iptables-save execution.
	SaveTimeout = 5 * time.Second
	// MaxOutput bounds the iptables-save output.
	MaxOutput = 1 << 20
)

// Signal is the Wardbell signal fed by a drop rule.
type Signal string

const (
	SignalMirror  Signal = "mirror"
	SignalLateral Signal = "lateral"
)

// Rule is one OpenWard zone drop rule.
type Rule struct {
	ID          string
	Source      string
	Destination string
	Signal      Signal
}

var rules = []Rule{
	{ID: "guest_to_all", Source: "10.200.200.200-10.200.200.254", Destination: "10.200.200.0/24", Signal: SignalLateral},
	{ID: "gamer_to_internal", Source: "10.200.200.150-10.200.200.199", Destination: "10.200.200.2-10.200.200.149", Signal: SignalLateral},
	{ID: "gamer_to_guest", Source: "10.200.200.150-10.200.200.199", Destination: "10.200.200.200-10.200.200.254", Signal: SignalLateral},
	{ID: "employee_to_servers", Source: "10.200.200.100-10.200.200.149", Destination: "10.200.200.2-10.200.200.49", Signal: SignalLateral},
	{ID: "employee_to_humans", Source: "10.200.200.100-10.200.200.149", Destination: "10.200.200.100-10.200.200.254", Signal: SignalLateral},
	{ID: "server_to_admin", Source: "10.200.200.16-10.200.200.99", Destination: "10.200.200.2-10.200.200.15", Signal: SignalMirror},
	{ID: "server_to_humans", Source: "10.200.200.16-10.200.200.99", Destination: "10.200.200.100-10.200.200.254", Signal: SignalMirror},
}

func lookupRule(source, destination string) (Rule, bool) {
	for _, rule := range rules {
		if rule.Source == source && rule.Destination == destination {
			return rule, true
		}
	}
	return Rule{}, false
}

// Collector reads the live FORWARD drop counters on every scrape.
type Collector struct {
	runner hostcmd.Runner
	mu     sync.Mutex

	drops   *prometheus.Desc
	matched *prometheus.Desc
	success *prometheus.Desc
}

// NewCollector builds a collector over the given command runner.
func NewCollector(runner hostcmd.Runner) *Collector {
	return &Collector{
		runner: runner,
		drops: prometheus.NewDesc(
			"openward_firewall_drops_total",
			"Dropped packets per OpenWard zone rule.",
			[]string{"rule", "signal"}, nil,
		),
		matched: prometheus.NewDesc(
			"openward_firewall_rules_matched",
			"Number of OpenWard zone rules matched in the latest scrape.",
			nil, nil,
		),
		success: prometheus.NewDesc(
			"openward_firewall_scrape_success",
			"Whether the last firewall scrape succeeded.",
			nil, nil,
		),
	}
}

// Describe implements prometheus.Collector.
func (c *Collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.drops
	ch <- c.matched
	ch <- c.success
}

// Collect implements prometheus.Collector.
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	defer c.mu.Unlock()

	counters, err := c.scrape(context.Background())
	if err != nil {
		ch <- prometheus.MustNewConstMetric(c.success, prometheus.GaugeValue, 0)
		ch <- prometheus.MustNewConstMetric(c.matched, prometheus.GaugeValue, 0)
		return
	}
	ch <- prometheus.MustNewConstMetric(c.success, prometheus.GaugeValue, 1)
	ch <- prometheus.MustNewConstMetric(c.matched, prometheus.GaugeValue, float64(len(counters)))
	for _, rule := range rules {
		packets, ok := counters[rule.ID]
		if !ok {
			continue
		}
		ch <- prometheus.MustNewConstMetric(c.drops, prometheus.CounterValue, float64(packets), rule.ID, string(rule.Signal))
	}
}

func (c *Collector) scrape(ctx context.Context) (map[string]uint64, error) {
	commandCtx, cancel := context.WithTimeout(ctx, SaveTimeout)
	defer cancel()

	output, err := c.runner.Run(commandCtx, []string{"iptables-save", "-c", "-t", "filter"}, MaxOutput)
	if err != nil {
		return nil, fmt.Errorf("iptables-save: %w", err)
	}
	return parseRules(output)
}

func parseRules(output []byte) (map[string]uint64, error) {
	counters := make(map[string]uint64, len(rules))
	for _, line := range strings.Split(string(output), "\n") {
		packets, rule, ok, err := parseRuleLine(line)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if _, exists := counters[rule.ID]; exists {
			return nil, fmt.Errorf("duplicate firewall rule %q", rule.ID)
		}
		counters[rule.ID] = packets
	}
	return counters, nil
}

func parseRuleLine(line string) (uint64, Rule, bool, error) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "[") {
		return 0, Rule{}, false, nil
	}
	closeIndex := strings.Index(line, "]")
	if closeIndex < 0 {
		return 0, Rule{}, false, nil
	}
	counter := line[1:closeIndex]
	parts := strings.SplitN(counter, ":", 2)
	if len(parts) != 2 {
		return 0, Rule{}, false, nil
	}
	packets, err := strconv.ParseUint(parts[0], 10, 64)
	if err != nil {
		return 0, Rule{}, false, nil
	}
	if _, err := strconv.ParseUint(parts[1], 10, 64); err != nil {
		return 0, Rule{}, false, nil
	}

	fields := strings.Fields(strings.TrimSpace(line[closeIndex+1:]))
	if len(fields) < 3 || fields[0] != "-A" || fields[1] != "FORWARD" {
		return 0, Rule{}, false, nil
	}
	options := fields[2:]

	var source, destination, iface, state, jump string
	for i := 0; i < len(options); i++ {
		switch options[i] {
		case "-i":
			if i+1 < len(options) {
				iface = options[i+1]
				i++
			}
		case "-d":
			if i+1 < len(options) {
				destination = options[i+1]
				i++
			}
		case "--src-range":
			if i+1 < len(options) {
				source = options[i+1]
				i++
			}
		case "--dst-range":
			if i+1 < len(options) {
				destination = options[i+1]
				i++
			}
		case "--state":
			if i+1 < len(options) {
				state = options[i+1]
				i++
			}
		case "-j":
			if i+1 < len(options) {
				jump = options[i+1]
				i++
			}
		case "-m":
			i++
		}
	}
	if iface != "wg0" || jump != "DROP" || !strings.Contains(state, "NEW") {
		return 0, Rule{}, false, nil
	}
	rule, ok := lookupRule(source, destination)
	if !ok {
		return 0, Rule{}, false, nil
	}
	return packets, rule, true, nil
}
