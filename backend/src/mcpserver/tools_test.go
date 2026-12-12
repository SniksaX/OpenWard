package mcpserver

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openward/src/hostcmd"
	"openward/src/stats"
	"openward/src/types"
)

type fakeStats struct {
	snapshot stats.Snapshot
	err      error
}

func (f fakeStats) Snapshot() (stats.Snapshot, error) {
	return f.snapshot, f.err
}

type fakeWireGuard struct {
	status WireGuardStatus
	err    error
}

func (f fakeWireGuard) Status() (WireGuardStatus, error) {
	return f.status, f.err
}

type fakePeerKeys struct {
	keys []string
	err  error
}

func (f fakePeerKeys) ActivePeerKeys() ([]string, error) {
	return f.keys, f.err
}

type fakeProc struct {
	mem       string
	memErr    error
	procs     []Process
	procsErr  error
	uptime    UptimeLoad
	uptimeErr error
}

func (f fakeProc) MemInfo() (string, error) {
	return f.mem, f.memErr
}

func (f fakeProc) TopByRSS(limit int) ([]Process, error) {
	if f.procsErr != nil {
		return nil, f.procsErr
	}
	procs := f.procs
	if limit > 0 && len(procs) > limit {
		procs = procs[:limit]
	}
	return procs, nil
}

func (f fakeProc) UptimeLoad() (UptimeLoad, error) {
	return f.uptime, f.uptimeErr
}

type fakeDisk struct {
	usage DiskUsage
	err   error
}

func (f fakeDisk) Statfs(string) (DiskUsage, error) {
	return f.usage, f.err
}

type fakeRunner struct {
	outputs map[string]string
	errOn   string
}

func (f fakeRunner) Run(ctx context.Context, argv []string, maxOutput int) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("command context has no deadline")
	}
	key := strings.Join(argv, " ")
	if key == f.errOn {
		return nil, errors.New("exit status 1")
	}
	output, ok := f.outputs[key]
	if !ok {
		return nil, errors.New("unexpected command: " + key)
	}
	if maxOutput > 0 && len(output) > maxOutput {
		return nil, hostcmd.ErrOutputTooLarge
	}
	return []byte(output), nil
}

func healthyDeps() Deps {
	return Deps{
		Stats: fakeStats{snapshot: stats.Snapshot{
			LiveStatsOK: true,
			Peers: []stats.Peer{{
				Name:          "alpha",
				IP:            "10.200.200.2",
				Zone:          types.RoleAdmin,
				LastHandshake: time.Now().Add(-90 * time.Second).Unix(),
				RX:            1024,
				TX:            2048,
			}},
		}},
		WireGuard: fakeWireGuard{status: WireGuardStatus{
			Up:             true,
			ListenPort:     51820,
			PublicKey:      "SERVER-PUBLIC-KEY",
			PeerPublicKeys: []string{"pk-alpha"},
		}},
		PeerKeys: fakePeerKeys{keys: []string{"pk-alpha"}},
		Proc: fakeProc{
			mem:    "MemTotal: 1024 kB\nMemFree: 512 kB\n",
			procs:  []Process{{PID: 1, Name: "init", RSSBytes: 1000}, {PID: 2, Name: "worker", RSSBytes: 2000}},
			uptime: UptimeLoad{UptimeSeconds: 12345, Load1: 0.1, Load5: 0.2, Load15: 0.3},
		},
		Disk: fakeDisk{usage: DiskUsage{
			Path: "/", TotalBytes: 1000, FreeBytes: 400, UsedBytes: 600, UsedPercent: 60,
		}},
		Runner: fakeRunner{outputs: map[string]string{
			"iptables -S FORWARD":            "-P FORWARD DROP\n-A FORWARD -j ACCEPT\n",
			"iptables -t nat -S POSTROUTING": "-P POSTROUTING ACCEPT\n",
		}},
	}
}

func newTestServer(t *testing.T, deps Deps) *Server {
	t.Helper()
	server, err := New(Config{Enabled: true, Token: strings.Repeat("t", 40), Addr: "10.200.200.1:4445"}, deps, "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return server
}

func TestToolRegistry(t *testing.T) {
	server := newTestServer(t, healthyDeps())

	want := []string{
		"disk_usage",
		"firewall_rules",
		"list_peers",
		"memory",
		"top_processes",
		"uptime_load",
		"wg_status",
	}
	if len(server.tools) != len(want) {
		t.Fatalf("tool count = %d, want %d", len(server.tools), len(want))
	}
	for _, name := range want {
		if _, ok := server.tools[name]; !ok {
			t.Fatalf("tool %q is not registered", name)
		}
	}
}

func TestToolResults(t *testing.T) {
	handshakePeer := func(handshake int64) stats.Snapshot {
		return stats.Snapshot{
			LiveStatsOK: true,
			Peers:       []stats.Peer{{Name: "alpha", IP: "10.200.200.2", Zone: types.RoleAdmin, LastHandshake: handshake, RX: 1024, TX: 2048}},
		}
	}
	longMemInfo := strings.Repeat("MemTotal: 1024 kB\n", 2000)

	tests := []struct {
		name         string
		tool         string
		deps         func() Deps
		wantErr      bool
		wantContains []string
	}{
		{
			name: "wg status",
			tool: "wg_status",
			deps: healthyDeps,
			wantContains: []string{
				`"interface":"wg0"`, `"up":true`, `"listen_port":51820`,
				`"kernel_peer_count":1`, `"only_in_database":[]`, `"only_in_kernel":[]`,
			},
		},
		{
			name: "wg status drift",
			tool: "wg_status",
			deps: func() Deps {
				deps := healthyDeps()
				deps.PeerKeys = fakePeerKeys{keys: []string{"pk-a", "pk-b", "pk-c"}}
				deps.WireGuard = fakeWireGuard{status: WireGuardStatus{
					Up: true, ListenPort: 51820, PublicKey: "SERVER",
					PeerPublicKeys: []string{"pk-b", "pk-c", "pk-d"},
				}}
				return deps
			},
			wantContains: []string{`"only_in_database":["pk-a"]`, `"only_in_kernel":["pk-d"]`},
		},
		{
			name: "wg status interface down",
			tool: "wg_status",
			deps: func() Deps {
				deps := healthyDeps()
				deps.WireGuard = fakeWireGuard{status: WireGuardStatus{Up: false}}
				return deps
			},
			wantContains: []string{`"up":false`, `"kernel_peer_count":0`},
		},
		{
			name: "list peers",
			tool: "list_peers",
			deps: healthyDeps,
			wantContains: []string{
				`"live_stats_ok":true`, `"name":"alpha"`, `"ip":"10.200.200.2"`,
				`"zone":"admin"`, `"rx_bytes":1024`, `"tx_bytes":2048`, `"handshake_age_seconds"`,
			},
		},
		{
			name:         "list peers never handshaked",
			tool:         "list_peers",
			deps:         func() Deps { deps := healthyDeps(); deps.Stats = fakeStats{snapshot: handshakePeer(0)}; return deps },
			wantContains: []string{`"live_stats_ok":true`, `"name":"alpha"`},
		},
		{
			name:         "memory",
			tool:         "memory",
			deps:         healthyDeps,
			wantContains: []string{"MemTotal: 1024 kB"},
		},
		{
			name: "memory capped",
			tool: "memory",
			deps: func() Deps {
				deps := healthyDeps()
				deps.Proc = fakeProc{mem: longMemInfo}
				return deps
			},
			wantContains: []string{"MemTotal: 1024 kB", "[truncated]"},
		},
		{
			name:         "top processes",
			tool:         "top_processes",
			deps:         healthyDeps,
			wantContains: []string{`"pid":2`, `"name":"worker"`, `"pid":1`, `"name":"init"`},
		},
		{
			name:         "disk usage",
			tool:         "disk_usage",
			deps:         healthyDeps,
			wantContains: []string{`"path":"/"`, `"total_bytes":1000`, `"used_percent":60`},
		},
		{
			name:         "uptime and load",
			tool:         "uptime_load",
			deps:         healthyDeps,
			wantContains: []string{`"uptime_seconds":12345`, `"load1":0.1`, `"load5":0.2`, `"load15":0.3`},
		},
		{
			name:         "firewall rules",
			tool:         "firewall_rules",
			deps:         healthyDeps,
			wantContains: []string{"FORWARD", "POSTROUTING"},
		},
		{
			name: "wg status error",
			tool: "wg_status",
			deps: func() Deps {
				deps := healthyDeps()
				deps.WireGuard = fakeWireGuard{err: errors.New("wgctrl unavailable")}
				return deps
			},
			wantErr:      true,
			wantContains: []string{"wireguard status unavailable"},
		},
		{
			name: "wg status database error",
			tool: "wg_status",
			deps: func() Deps {
				deps := healthyDeps()
				deps.PeerKeys = fakePeerKeys{err: errors.New("database unavailable")}
				return deps
			},
			wantErr:      true,
			wantContains: []string{"database peer list unavailable"},
		},
		{
			name: "list peers error",
			tool: "list_peers",
			deps: func() Deps {
				deps := healthyDeps()
				deps.Stats = fakeStats{err: errors.New("snapshot failed")}
				return deps
			},
			wantErr:      true,
			wantContains: []string{"peer snapshot unavailable"},
		},
		{
			name: "memory error",
			tool: "memory",
			deps: func() Deps {
				deps := healthyDeps()
				deps.Proc = fakeProc{memErr: errors.New("read failed")}
				return deps
			},
			wantErr:      true,
			wantContains: []string{"meminfo unavailable"},
		},
		{
			name: "top processes error",
			tool: "top_processes",
			deps: func() Deps {
				deps := healthyDeps()
				deps.Proc = fakeProc{procsErr: errors.New("read failed")}
				return deps
			},
			wantErr:      true,
			wantContains: []string{"process list unavailable"},
		},
		{
			name: "disk usage error",
			tool: "disk_usage",
			deps: func() Deps {
				deps := healthyDeps()
				deps.Disk = fakeDisk{err: errors.New("statfs failed")}
				return deps
			},
			wantErr:      true,
			wantContains: []string{"disk usage unavailable"},
		},
		{
			name: "uptime and load error",
			tool: "uptime_load",
			deps: func() Deps {
				deps := healthyDeps()
				deps.Proc = fakeProc{uptimeErr: errors.New("read failed")}
				return deps
			},
			wantErr:      true,
			wantContains: []string{"uptime and load unavailable"},
		},
		{
			name: "firewall forward error",
			tool: "firewall_rules",
			deps: func() Deps {
				deps := healthyDeps()
				deps.Runner = fakeRunner{errOn: "iptables -S FORWARD"}
				return deps
			},
			wantErr:      true,
			wantContains: []string{"firewall rules unavailable"},
		},
		{
			name: "firewall postrouting error",
			tool: "firewall_rules",
			deps: func() Deps {
				deps := healthyDeps()
				deps.Runner = fakeRunner{errOn: "iptables -t nat -S POSTROUTING"}
				return deps
			},
			wantErr:      true,
			wantContains: []string{"firewall rules unavailable"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := newTestServer(t, tc.deps())
			result, err := server.tools[tc.tool](context.Background())
			if err != nil {
				t.Fatalf("tool %q returned a protocol error: %v", tc.tool, err)
			}
			if result.IsError != tc.wantErr {
				t.Fatalf("IsError = %v, want %v", result.IsError, tc.wantErr)
			}
			text := firstText(t, result)
			for _, want := range tc.wantContains {
				if !strings.Contains(text, want) {
					t.Fatalf("result for %q = %q, missing %q", tc.tool, text, want)
				}
			}
			if tc.tool == "list_peers" && strings.Contains(text, `"handshake_age_seconds"`) && strings.Contains(tc.name, "never handshaked") {
				t.Fatalf("never handshaked peer must not have a handshake age: %s", text)
			}
		})
	}
}

func TestTopProcessesHasNoCommandLine(t *testing.T) {
	server := newTestServer(t, healthyDeps())
	result, err := server.tools["top_processes"](context.Background())
	if err != nil {
		t.Fatalf("top_processes: %v", err)
	}
	text := firstText(t, result)
	for _, banned := range []string{"cmdline", "environ", "rss_bytes"} {
		if strings.Contains(text, banned) {
			t.Fatalf("top_processes output contains %q: %s", banned, text)
		}
	}
}

func firstText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if len(result.Content) == 0 {
		t.Fatal("tool result has no content")
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("tool result content is %T, want *mcp.TextContent", result.Content[0])
	}
	return text.Text
}
