package firewall

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	dto "github.com/prometheus/client_model/go"

	"github.com/prometheus/client_golang/prometheus"

	"openward/src/hostcmd"
)

const noise = ":FORWARD DROP [0:0]\n" +
	"[1668219:2123963341] -A FORWARD -o wg0 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT\n" +
	"[13784895:4656383569] -A FORWARD -i wg0 -j ACCEPT\n" +
	"[1785087:1610337813] -A FORWARD -j DOCKER-USER\n"

var fixtureBodies = map[string]string{
	"guest_to_all":        "-A FORWARD -d 10.200.200.0/24 -i wg0 -m iprange --src-range 10.200.200.200-10.200.200.254 -m state --state NEW -j DROP",
	"gamer_to_internal":   "-A FORWARD -i wg0 -m iprange --src-range 10.200.200.150-10.200.200.199 -m iprange --dst-range 10.200.200.2-10.200.200.149 -m state --state NEW -j DROP",
	"gamer_to_guest":      "-A FORWARD -i wg0 -m iprange --src-range 10.200.200.150-10.200.200.199 -m iprange --dst-range 10.200.200.200-10.200.200.254 -m state --state NEW -j DROP",
	"employee_to_servers": "-A FORWARD -i wg0 -m iprange --src-range 10.200.200.100-10.200.200.149 -m iprange --dst-range 10.200.200.2-10.200.200.49 -m state --state NEW -j DROP",
	"employee_to_humans":  "-A FORWARD -i wg0 -m iprange --src-range 10.200.200.100-10.200.200.149 -m iprange --dst-range 10.200.200.100-10.200.200.254 -m state --state NEW -j DROP",
	"server_to_admin":     "-A FORWARD -i wg0 -m iprange --src-range 10.200.200.16-10.200.200.99 -m iprange --dst-range 10.200.200.2-10.200.200.15 -m state --state NEW -j DROP",
	"server_to_humans":    "-A FORWARD -i wg0 -m iprange --src-range 10.200.200.16-10.200.200.99 -m iprange --dst-range 10.200.200.100-10.200.200.254 -m state --state NEW -j DROP",
}

var fixtureOrder = []string{
	"server_to_humans",
	"server_to_admin",
	"employee_to_humans",
	"employee_to_servers",
	"gamer_to_guest",
	"gamer_to_internal",
	"guest_to_all",
}

var fixturePackets = map[string]uint64{
	"guest_to_all":        10,
	"gamer_to_internal":   20,
	"gamer_to_guest":      30,
	"employee_to_servers": 40,
	"employee_to_humans":  50,
	"server_to_admin":     60,
	"server_to_humans":    70,
}

func ruleLine(packets uint64, body string) string {
	return fmt.Sprintf("[%d:%d] %s", packets, packets*100, body)
}

func fixtureOutput(skip string, duplicate bool, shuffle bool) string {
	var builder strings.Builder
	builder.WriteString(noise)
	for _, id := range fixtureOrder {
		if id == skip {
			continue
		}
		body := fixtureBodies[id]
		if shuffle {
			body = shuffleOptions(body)
		}
		builder.WriteString(ruleLine(fixturePackets[id], body) + "\n")
	}
	if duplicate {
		builder.WriteString(ruleLine(999, fixtureBodies["employee_to_servers"]) + "\n")
	}
	builder.WriteString("garbage line without a counter\n")
	return builder.String()
}

func shuffleOptions(body string) string {
	fields := strings.Fields(body)
	if len(fields) < 4 {
		return body
	}
	head := fields[:3] // -A FORWARD
	options := fields[3:]
	// Move the destination match before the source match and the state match
	// before the interface match. The rule is the same, only the order changes.
	var reordered []string
	var source, destination, rest []string
	for i := 0; i < len(options); i++ {
		switch options[i] {
		case "--src-range":
			source = append(source, options[i], options[i+1])
			i++
		case "--dst-range":
			destination = append(destination, options[i], options[i+1])
			i++
		default:
			rest = append(rest, options[i])
		}
	}
	reordered = append(reordered, rest...)
	reordered = append(reordered, destination...)
	reordered = append(reordered, source...)
	return strings.Join(append(head, reordered...), " ")
}

type fakeRunner struct {
	output []byte
	err    error
}

func (f fakeRunner) Run(ctx context.Context, argv []string, maxOutput int) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("command context has no deadline")
	}
	want := "iptables-save -c -t filter"
	if got := strings.Join(argv, " "); got != want {
		return nil, fmt.Errorf("argv = %q, want %q", got, want)
	}
	if maxOutput != MaxOutput {
		return nil, fmt.Errorf("maxOutput = %d, want %d", maxOutput, MaxOutput)
	}
	return f.output, f.err
}

func gatherFamilies(t *testing.T, collector prometheus.Collector) map[string]*dto.MetricFamily {
	t.Helper()
	registry := prometheus.NewRegistry()
	if err := registry.Register(collector); err != nil {
		t.Fatalf("register collector: %v", err)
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

func labelValue(metric *dto.Metric, name string) string {
	for _, label := range metric.GetLabel() {
		if label.GetName() == name {
			return label.GetValue()
		}
	}
	return ""
}

func TestFirewallCollector(t *testing.T) {
	allDrops := fixturePackets

	tests := []struct {
		name        string
		output      string
		runErr      error
		wantErr     bool
		wantMatched int
		wantDrops   map[string]uint64
		wantSuccess float64
	}{
		{
			name:        "all rules matched with nonzero counters",
			output:      fixtureOutput("", false, false),
			wantMatched: 7,
			wantDrops:   allDrops,
			wantSuccess: 1,
		},
		{
			name:        "option order shuffled",
			output:      fixtureOutput("", false, true),
			wantMatched: 7,
			wantDrops:   allDrops,
			wantSuccess: 1,
		},
		{
			name:        "duplicate rule",
			output:      fixtureOutput("", true, false),
			wantErr:     true,
			wantMatched: 0,
			wantSuccess: 0,
		},
		{
			name:        "missing rule keeps success",
			output:      fixtureOutput("gamer_to_guest", false, false),
			wantMatched: 6,
			wantDrops: map[string]uint64{
				"guest_to_all":        10,
				"gamer_to_internal":   20,
				"employee_to_servers": 40,
				"employee_to_humans":  50,
				"server_to_admin":     60,
				"server_to_humans":    70,
			},
			wantSuccess: 1,
		},
		{
			name:        "empty output",
			output:      "",
			wantMatched: 0,
			wantDrops:   map[string]uint64{},
			wantSuccess: 1,
		},
		{
			name:        "runner error",
			runErr:      errors.New("iptables-save failed"),
			wantErr:     true,
			wantMatched: 0,
			wantSuccess: 0,
		},
		{
			name:        "output over cap",
			runErr:      hostcmd.ErrOutputTooLarge,
			wantErr:     true,
			wantMatched: 0,
			wantSuccess: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			collector := NewCollector(fakeRunner{output: []byte(tc.output), err: tc.runErr})

			counters, err := collector.scrape(context.Background())
			if tc.wantErr {
				if err == nil {
					t.Fatal("scrape() error = nil, want error")
				}
			} else {
				if err != nil {
					t.Fatalf("scrape() error = %v", err)
				}
				if len(counters) != tc.wantMatched {
					t.Fatalf("matched = %d, want %d (%v)", len(counters), tc.wantMatched, counters)
				}
				for id, want := range tc.wantDrops {
					if got := counters[id]; got != want {
						t.Fatalf("rule %q packets = %d, want %d", id, got, want)
					}
				}
			}

			families := gatherFamilies(t, collector)
			successFamily, ok := families["openward_firewall_scrape_success"]
			if !ok {
				t.Fatal("openward_firewall_scrape_success family missing")
			}
			if got := successFamily.GetMetric()[0].GetGauge().GetValue(); got != tc.wantSuccess {
				t.Fatalf("scrape success = %v, want %v", got, tc.wantSuccess)
			}
			matchedFamily, ok := families["openward_firewall_rules_matched"]
			if !ok {
				t.Fatal("openward_firewall_rules_matched family missing")
			}
			if got := matchedFamily.GetMetric()[0].GetGauge().GetValue(); int(got) != tc.wantMatched {
				t.Fatalf("rules matched = %v, want %d", got, tc.wantMatched)
			}
			dropsFamily, hasDrops := families["openward_firewall_drops_total"]
			if tc.wantSuccess == 0 {
				if hasDrops {
					t.Fatal("drop counters must not be served when the scrape fails")
				}
				return
			}
			if tc.wantMatched == 0 {
				if hasDrops && len(dropsFamily.GetMetric()) != 0 {
					t.Fatalf("drop series = %d, want 0", len(dropsFamily.GetMetric()))
				}
				return
			}
			if !hasDrops {
				t.Fatal("openward_firewall_drops_total family missing")
			}
			if len(dropsFamily.GetMetric()) != tc.wantMatched {
				t.Fatalf("drop series = %d, want %d", len(dropsFamily.GetMetric()), tc.wantMatched)
			}
			for _, metric := range dropsFamily.GetMetric() {
				ruleID := labelValue(metric, "rule")
				want, ok := tc.wantDrops[ruleID]
				if !ok {
					t.Fatalf("unexpected rule series %q", ruleID)
				}
				got := metric.GetCounter().GetValue()
				if uint64(got) != want {
					t.Fatalf("rule %q counter = %v, want %d", ruleID, got, want)
				}
				signal := labelValue(metric, "signal")
				expectedSignal := string(SignalLateral)
				if strings.HasPrefix(ruleID, "server_") {
					expectedSignal = string(SignalMirror)
				}
				if signal != expectedSignal {
					t.Fatalf("rule %q signal = %q, want %q", ruleID, signal, expectedSignal)
				}
			}
		})
	}
}

func TestFirewallCollectorConcurrentScrapes(t *testing.T) {
	collector := NewCollector(fakeRunner{output: []byte(fixtureOutput("", false, false))})
	registry := prometheus.NewRegistry()
	if err := registry.Register(collector); err != nil {
		t.Fatalf("register: %v", err)
	}

	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 5; j++ {
				if _, err := registry.Gather(); err != nil {
					t.Errorf("gather: %v", err)
					return
				}
			}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}
}
