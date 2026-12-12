package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openward/src/hostcmd"
)

const (
	firewallTimeout  = 5 * time.Second
	maxCommandOutput = 32 << 10
	maxMemInfoOutput = 16 << 10
	topProcessLimit  = 10
)

func registerTools(s *Server, deps Deps) {
	s.addTool(
		"wg_status",
		"WireGuard status",
		"Read-only WireGuard interface status and peer drift between the database and the kernel.",
		func(context.Context) (*mcp.CallToolResult, error) { return wgStatus(deps) },
	)
	s.addTool(
		"list_peers",
		"List peers",
		"List active peers with zone, handshake age and receive and transmit counters.",
		func(context.Context) (*mcp.CallToolResult, error) { return listPeers(deps) },
	)
	s.addTool(
		"memory",
		"Memory",
		"Read /proc/meminfo.",
		func(context.Context) (*mcp.CallToolResult, error) { return memory(deps) },
	)
	s.addTool(
		"top_processes",
		"Top processes",
		"List the ten largest processes by resident memory, name and pid only.",
		func(context.Context) (*mcp.CallToolResult, error) { return topProcesses(deps) },
	)
	s.addTool(
		"disk_usage",
		"Disk usage",
		"Report root filesystem usage with statfs.",
		func(context.Context) (*mcp.CallToolResult, error) { return diskUsage(deps) },
	)
	s.addTool(
		"uptime_load",
		"Uptime and load",
		"Read /proc/uptime and /proc/loadavg.",
		func(context.Context) (*mcp.CallToolResult, error) { return uptimeLoad(deps) },
	)
	s.addTool(
		"firewall_rules",
		"Firewall rules",
		"Read the FORWARD and nat POSTROUTING iptables rules.",
		func(ctx context.Context) (*mcp.CallToolResult, error) { return firewallRules(ctx, deps) },
	)
}

type wgStatusPayload struct {
	Interface       string   `json:"interface"`
	Up              bool     `json:"up"`
	ListenPort      int      `json:"listen_port"`
	PublicKey       string   `json:"public_key"`
	KernelPeerCount int      `json:"kernel_peer_count"`
	OnlyInDatabase  []string `json:"only_in_database"`
	OnlyInKernel    []string `json:"only_in_kernel"`
}

func wgStatus(deps Deps) (*mcp.CallToolResult, error) {
	status, err := deps.WireGuard.Status()
	if err != nil {
		return toolError("wireguard status unavailable: %v", err)
	}
	dbKeys, err := deps.PeerKeys.ActivePeerKeys()
	if err != nil {
		return toolError("database peer list unavailable: %v", err)
	}

	inKernel := make(map[string]bool, len(status.PeerPublicKeys))
	for _, key := range status.PeerPublicKeys {
		inKernel[key] = true
	}
	inDatabase := make(map[string]bool, len(dbKeys))
	for _, key := range dbKeys {
		inDatabase[key] = true
	}

	onlyInDatabase := make([]string, 0)
	for _, key := range dbKeys {
		if !inKernel[key] {
			onlyInDatabase = append(onlyInDatabase, key)
		}
	}
	onlyInKernel := make([]string, 0)
	for _, key := range status.PeerPublicKeys {
		if !inDatabase[key] {
			onlyInKernel = append(onlyInKernel, key)
		}
	}
	sort.Strings(onlyInDatabase)
	sort.Strings(onlyInKernel)

	return jsonResult(wgStatusPayload{
		Interface:       "wg0",
		Up:              status.Up,
		ListenPort:      status.ListenPort,
		PublicKey:       status.PublicKey,
		KernelPeerCount: len(status.PeerPublicKeys),
		OnlyInDatabase:  onlyInDatabase,
		OnlyInKernel:    onlyInKernel,
	})
}

type peerPayload struct {
	Name                string `json:"name"`
	IP                  string `json:"ip"`
	Zone                string `json:"zone"`
	HandshakeAgeSeconds *int64 `json:"handshake_age_seconds,omitempty"`
	RXBytes             uint64 `json:"rx_bytes"`
	TXBytes             uint64 `json:"tx_bytes"`
}

type listPeersPayload struct {
	LiveStatsOK bool          `json:"live_stats_ok"`
	Peers       []peerPayload `json:"peers"`
}

func listPeers(deps Deps) (*mcp.CallToolResult, error) {
	snapshot, err := deps.Stats.Snapshot()
	if err != nil {
		return toolError("peer snapshot unavailable: %v", err)
	}

	now := time.Now().Unix()
	peers := make([]peerPayload, 0, len(snapshot.Peers))
	for _, peer := range snapshot.Peers {
		row := peerPayload{
			Name:    peer.Name,
			IP:      peer.IP,
			Zone:    string(peer.Zone),
			RXBytes: peer.RX,
			TXBytes: peer.TX,
		}
		if peer.LastHandshake != 0 {
			age := now - peer.LastHandshake
			if age < 0 {
				age = 0
			}
			row.HandshakeAgeSeconds = &age
		}
		peers = append(peers, row)
	}

	return jsonResult(listPeersPayload{LiveStatsOK: snapshot.LiveStatsOK, Peers: peers})
}

func memory(deps Deps) (*mcp.CallToolResult, error) {
	body, err := deps.Proc.MemInfo()
	if err != nil {
		return toolError("meminfo unavailable: %v", err)
	}
	return textResult(capText(body, maxMemInfoOutput))
}

type processPayload struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
}

func topProcesses(deps Deps) (*mcp.CallToolResult, error) {
	processes, err := deps.Proc.TopByRSS(topProcessLimit)
	if err != nil {
		return toolError("process list unavailable: %v", err)
	}
	payload := make([]processPayload, 0, len(processes))
	for _, process := range processes {
		payload = append(payload, processPayload{PID: process.PID, Name: process.Name})
	}
	return jsonResult(payload)
}

func diskUsage(deps Deps) (*mcp.CallToolResult, error) {
	usage, err := deps.Disk.Statfs("/")
	if err != nil {
		return toolError("disk usage unavailable: %v", err)
	}
	return jsonResult(usage)
}

func uptimeLoad(deps Deps) (*mcp.CallToolResult, error) {
	values, err := deps.Proc.UptimeLoad()
	if err != nil {
		return toolError("uptime and load unavailable: %v", err)
	}
	return jsonResult(values)
}

type firewallPayload struct {
	Forward        string `json:"forward"`
	NATPostrouting string `json:"nat_postrouting"`
}

func firewallRules(ctx context.Context, deps Deps) (*mcp.CallToolResult, error) {
	forward, err := runFixed(ctx, deps.Runner, []string{"iptables", "-S", "FORWARD"})
	if err != nil {
		return toolError("firewall rules unavailable: %v", err)
	}
	postrouting, err := runFixed(ctx, deps.Runner, []string{"iptables", "-t", "nat", "-S", "POSTROUTING"})
	if err != nil {
		return toolError("firewall rules unavailable: %v", err)
	}
	return jsonResult(firewallPayload{Forward: forward, NATPostrouting: postrouting})
}

func runFixed(ctx context.Context, runner hostcmd.Runner, argv []string) (string, error) {
	commandCtx, cancel := context.WithTimeout(ctx, firewallTimeout)
	defer cancel()
	output, err := runner.Run(commandCtx, argv, maxCommandOutput)
	if err != nil {
		return "", fmt.Errorf("%s failed: %w", strings.Join(argv, " "), err)
	}
	return capText(string(output), maxCommandOutput), nil
}

func capText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "\n[truncated]"
}

func jsonResult(value any) (*mcp.CallToolResult, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return toolError("encode result: %v", err)
	}
	return textResult(string(data))
}

func textResult(text string) (*mcp.CallToolResult, error) {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
	}, nil
}

func toolError(format string, args ...any) (*mcp.CallToolResult, error) {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, args...)}},
	}, nil
}
