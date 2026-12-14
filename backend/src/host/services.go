package host

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"openward/src/hostcmd"
)

const (
	// ServiceTimeout bounds one systemctl is-active execution.
	ServiceTimeout = 2 * time.Second
	// serviceMaxOutput bounds the systemctl output.
	serviceMaxOutput = 4096
)

// DefaultServiceUnits is the fixed allowlist of units reported by the service
// collector.
var DefaultServiceUnits = []string{"openward", "wg-quick@wg0", "nginx"}

var allowedServiceUnits = map[string]bool{
	"openward":     true,
	"wg-quick@wg0": true,
	"nginx":        true,
}

// ServiceCollector reports whether allowlisted systemd units are active.
type ServiceCollector struct {
	runner hostcmd.Runner
	units  []string

	up      *prometheus.Desc
	success *prometheus.Desc
}

// NewServiceCollector builds the service collector. Empty units select
// DefaultServiceUnits. Any unit outside the allowlist is rejected.
func NewServiceCollector(runner hostcmd.Runner, units []string) (*ServiceCollector, error) {
	if runner == nil {
		return nil, errors.New("host: nil command runner")
	}
	if len(units) == 0 {
		units = DefaultServiceUnits
	}
	selected := make([]string, 0, len(units))
	seen := make(map[string]bool, len(units))
	for _, unit := range units {
		if !allowedServiceUnits[unit] {
			return nil, fmt.Errorf("host: unsupported service unit %q", unit)
		}
		if seen[unit] {
			continue
		}
		seen[unit] = true
		selected = append(selected, unit)
	}
	return &ServiceCollector{
		runner: runner,
		units:  selected,
		up: prometheus.NewDesc(
			"openward_service_up",
			"Whether an allowlisted systemd unit is active (1) or not (0).",
			[]string{"unit"}, nil,
		),
		success: prometheus.NewDesc(
			"openward_service_scrape_success",
			"Whether the last service scrape executed every systemctl command.",
			nil, nil,
		),
	}, nil
}

// Describe implements prometheus.Collector.
func (c *ServiceCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.up
	ch <- c.success
}

// Collect implements prometheus.Collector.
func (c *ServiceCollector) Collect(ch chan<- prometheus.Metric) {
	success := 1.0
	for _, unit := range c.units {
		ctx, cancel := context.WithTimeout(context.Background(), ServiceTimeout)
		_, err := c.runner.Run(ctx, []string{"systemctl", "is-active", unit}, serviceMaxOutput)
		timedOut := ctx.Err() != nil
		cancel()

		up := 0.0
		if err == nil {
			up = 1.0
		} else {
			var exitErr *exec.ExitError
			if timedOut || !errors.As(err, &exitErr) {
				success = 0
			}
		}
		ch <- prometheus.MustNewConstMetric(c.up, prometheus.GaugeValue, up, unit)
	}
	if success == 0 {
		ch <- prometheus.MustNewConstMetric(c.success, prometheus.GaugeValue, 0)
		return
	}
	ch <- prometheus.MustNewConstMetric(c.success, prometheus.GaugeValue, 1)
}
