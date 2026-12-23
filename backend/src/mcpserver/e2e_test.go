package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"openward/src/db"
	"openward/src/stats"
	"openward/src/types"
)

type fakeLiveStats struct {
	stats []types.LivePeerStats
	err   error
}

func (f fakeLiveStats) LivePeerStats() ([]types.LivePeerStats, error) {
	return f.stats, f.err
}

type authTransport struct {
	token string
}

func (t authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+t.token)
	return http.DefaultTransport.RoundTrip(clone)
}

func TestMCPEndToEnd(t *testing.T) {
	const (
		sentinelPrivateKey = "SENTINEL-PRIVATE-KEY-9f1c2a"
		token              = "mcp-e2e-token-0123456789abcdef"
	)

	t.Setenv("DB_PATH", t.TempDir()+"/mcp-e2e.db")
	app, err := db.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = app.SQL.Close() })
	if err := app.Users.CreateTable(); err != nil {
		t.Fatalf("users CreateTable: %v", err)
	}
	if err := app.Peers.CreateTable(); err != nil {
		t.Fatalf("peers CreateTable: %v", err)
	}
	if err := app.Peers.AddPeer(types.Peer{
		Name:        "alpha",
		IPAddress:   "10.200.200.2",
		PublicKey:   "pk-alpha",
		Status:      "active",
		DeviceType:  types.Desktop,
		NetworkRole: types.RoleAdmin,
	}); err != nil {
		t.Fatalf("AddPeer: %v", err)
	}
	if _, err := app.SQL.Exec(`UPDATE peers SET client_config = ?`, "[Interface]\nPrivateKey = "+sentinelPrivateKey+"\n"); err != nil {
		t.Fatalf("store sentinel config: %v", err)
	}

	deps := healthyDeps()
	deps.Stats = stats.Collector{
		Peers: app.Peers,
		Live: fakeLiveStats{stats: []types.LivePeerStats{{
			PublicKey:     "pk-alpha",
			LastHandshake: time.Now().Add(-90 * time.Second).Unix(),
			TransferRX:    1024,
			TransferTX:    2048,
		}}},
	}
	deps.PeerKeys = fakePeerKeys{keys: []string{"pk-alpha"}}
	deps.WireGuard = fakeWireGuard{status: WireGuardStatus{
		Up:             true,
		ListenPort:     51820,
		PublicKey:      "SERVER-PUBLIC-KEY",
		PeerPublicKeys: []string{"pk-alpha"},
	}}

	server, err := New(Config{Enabled: true, Token: token, Addr: "10.200.200.1:4445"}, deps, "v0.6.0-test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	adminHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "10.200.200.5:1234"
		server.Handler().ServeHTTP(w, r)
	})
	httpServer := httptest.NewServer(adminHandler)
	defer httpServer.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "openward-e2e", Version: "0.0.1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             httpServer.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: authTransport{token: token}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer session.Close()

	toolList, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	wantNames := []string{
		"disk_usage",
		"firewall_rules",
		"list_peers",
		"memory",
		"top_processes",
		"uptime_load",
		"wg_status",
	}
	if len(toolList.Tools) != len(wantNames) {
		t.Fatalf("tool count = %d, want %d", len(toolList.Tools), len(wantNames))
	}
	gotNames := make([]string, 0, len(toolList.Tools))
	for _, tool := range toolList.Tools {
		gotNames = append(gotNames, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Fatalf("tool %q is not marked read-only", tool.Name)
		}
		schema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("marshal input schema for %q: %v", tool.Name, err)
		}
		if strings.Contains(string(schema), `"required"`) {
			t.Fatalf("tool %q declares arguments: %s", tool.Name, schema)
		}
	}
	sort.Strings(gotNames)
	if strings.Join(gotNames, ",") != strings.Join(wantNames, ",") {
		t.Fatalf("tool names = %v, want %v", gotNames, wantNames)
	}
	t.Logf("tools: %v", gotNames)

	var allOutput strings.Builder
	for _, name := range wantNames {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{}})
		if err != nil {
			t.Fatalf("CallTool(%q): %v", name, err)
		}
		if result.IsError {
			t.Fatalf("CallTool(%q) returned a tool error: %s", name, firstText(t, result))
		}
		text := firstText(t, result)
		if text == "" {
			t.Fatalf("CallTool(%q) returned empty content", name)
		}
		t.Logf("%s: %s", name, text)
		allOutput.WriteString(text)
	}

	output := allOutput.String()
	for _, banned := range []string{sentinelPrivateKey, "PRIVATE KEY", "client_config", "preshared"} {
		if strings.Contains(output, banned) {
			t.Fatalf("tool output contains forbidden value %q", banned)
		}
	}
}
