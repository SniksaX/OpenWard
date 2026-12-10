package services

import (
	"os"
	"strings"
	"testing"
	"unicode"

	"openward/src/db"
	"openward/src/types"
)

// goldenWg0Conf is the byte-exact wg0.conf produced by the pre-fix
// SyncWgConfig for cleanNameFixture below. It was captured by running the old
// code before sanitization was added, so normal names must stay identical.
const goldenWg0Conf = `[Interface]
Address = 10.200.200.1/24
ListenPort = 51820
PrivateKey = TEST_SERVER_PRIVATE_KEY_PLACEHOLDER

PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.200-10.200.200.254 -d 10.200.200.0/24 -m state --state NEW -j DROP
PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.150-10.200.200.199 -m iprange --dst-range 10.200.200.2-10.200.200.149 -m state --state NEW -j DROP
PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.150-10.200.200.199 -m iprange --dst-range 10.200.200.200-10.200.200.254 -m state --state NEW -j DROP
PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.100-10.200.200.149 -m iprange --dst-range 10.200.200.2-10.200.200.49 -m state --state NEW -j DROP
PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.100-10.200.200.149 -m iprange --dst-range 10.200.200.100-10.200.200.254 -m state --state NEW -j DROP
PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.16-10.200.200.99 -m iprange --dst-range 10.200.200.2-10.200.200.15 -m state --state NEW -j DROP
PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.16-10.200.200.99 -m iprange --dst-range 10.200.200.100-10.200.200.254 -m state --state NEW -j DROP
PostUp = iptables -A FORWARD -i %i -j ACCEPT
PostUp = iptables -t nat -A POSTROUTING -o eth0 -j MASQUERADE

PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.200-10.200.200.254 -d 10.200.200.0/24 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.150-10.200.200.199 -m iprange --dst-range 10.200.200.2-10.200.200.149 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.150-10.200.200.199 -m iprange --dst-range 10.200.200.200-10.200.200.254 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.100-10.200.200.149 -m iprange --dst-range 10.200.200.2-10.200.200.49 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.100-10.200.200.149 -m iprange --dst-range 10.200.200.100-10.200.200.254 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.16-10.200.200.99 -m iprange --dst-range 10.200.200.2-10.200.200.15 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.16-10.200.200.99 -m iprange --dst-range 10.200.200.100-10.200.200.254 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -j ACCEPT
PostDown = iptables -t nat -D POSTROUTING -o eth0 -j MASQUERADE

# ---------------------------------------------------------
# PEERS
# ---------------------------------------------------------

# / 02-15 / #Admin

# --- iPhone de Siraj ---
[Peer]
PublicKey = pk-admin-0000000000000000000000000000=
AllowedIPs = 10.200.200.2/32


# / 16-49 / #Hidden servers

# --- hidden-01 ---
[Peer]
PublicKey = pk-hidden-000000000000000000000000000=
AllowedIPs = 10.200.200.16/32


# / 50-99 / #Shared servers

# --- srv_01.prod ---
[Peer]
PublicKey = pk-shared-000000000000000000000000000=
AllowedIPs = 10.200.200.50/32


# / 100-149 / #Employees

# --- Éloïse-PC ---
[Peer]
PublicKey = pk-employee-0000000000000000000000000=
AllowedIPs = 10.200.200.100/32


# / 150-199 / #Gamers

# --- gamer-01 ---
[Peer]
PublicKey = pk-gamer-0000000000000000000000000000=
AllowedIPs = 10.200.200.150/32


# / 200-254 / #Guests

# --- guest-01 ---
[Peer]
PublicKey = pk-guest-0000000000000000000000000000=
AllowedIPs = 10.200.200.200/32

`

func cleanNameFixture() []types.Peer {
	return []types.Peer{
		{Name: "iPhone de Siraj", IPAddress: "10.200.200.2", PublicKey: "pk-admin-0000000000000000000000000000=", Status: "active", NetworkRole: types.RoleAdmin},
		{Name: "hidden-01", IPAddress: "10.200.200.16", PublicKey: "pk-hidden-000000000000000000000000000=", Status: "active", NetworkRole: types.RoleHiddenServer},
		{Name: "srv_01.prod", IPAddress: "10.200.200.50", PublicKey: "pk-shared-000000000000000000000000000=", Status: "active", NetworkRole: types.RoleSharedServer},
		{Name: "Éloïse-PC", IPAddress: "10.200.200.100", PublicKey: "pk-employee-0000000000000000000000000=", Status: "active", NetworkRole: types.RoleEmployee},
		{Name: "gamer-01", IPAddress: "10.200.200.150", PublicKey: "pk-gamer-0000000000000000000000000000=", Status: "active", NetworkRole: types.RoleGamer},
		{Name: "guest-01", IPAddress: "10.200.200.200", PublicKey: "pk-guest-0000000000000000000000000000=", Status: "active", NetworkRole: types.RoleGuest},
	}
}

// renderWg0Conf stores peers directly in a fresh DB (bypassing API validation,
// as a legacy row would) and returns the generated wg0.conf bytes.
func renderWg0Conf(t *testing.T, peers []types.Peer) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("APP_ENV", "dev")
	t.Setenv("WG_CONFIG_PATH", dir+"/wg0.conf")
	t.Setenv("WG_SERVER_PRIVATE_KEY", "TEST_SERVER_PRIVATE_KEY_PLACEHOLDER")
	t.Setenv("WG_EGRESS_IFACE", "eth0")
	t.Setenv("DB_PATH", dir+"/render.db")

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
	for _, p := range peers {
		if err := app.Peers.AddPeer(p); err != nil {
			t.Fatalf("AddPeer(%q): %v", p.Name, err)
		}
	}
	if err := SyncWgConfig(app.Peers); err != nil {
		t.Fatalf("SyncWgConfig: %v", err)
	}
	body, err := os.ReadFile(dir + "/wg0.conf")
	if err != nil {
		t.Fatalf("read wg0.conf: %v", err)
	}
	return string(body)
}

func TestSyncWgConfigCleanNamesByteIdenticalToPreFixOutput(t *testing.T) {
	got := renderWg0Conf(t, cleanNameFixture())
	if got != goldenWg0Conf {
		t.Fatalf("wg0.conf changed for clean names; got:\n%s\nwant:\n%s", got, goldenWg0Conf)
	}
}

func TestSanitizePeerName(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "clean latin", in: "iPhone de Siraj", want: "iPhone de Siraj"},
		{name: "clean accents", in: "Éloïse-PC", want: "Éloïse-PC"},
		{name: "newline removed", in: "\n", want: ""},
		{name: "carriage return removed", in: "\r", want: ""},
		{name: "injection payload flattened", in: "x\n[Interface]\nPostUp = id", want: "x[Interface]PostUp = id"},
		{name: "crlf removed", in: "a\r\nb", want: "ab"},
		{name: "nul removed", in: "a\x00b", want: "ab"},
		{name: "tab removed", in: "tab\there", want: "tabhere"},
		{name: "c1 control removed", in: "line\u0085sep", want: "linesep"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizePeerName(tc.in); got != tc.want {
				t.Fatalf("sanitizePeerName(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestStoredMaliciousNameDoesNotInjectWg0Conf(t *testing.T) {
	tests := []struct {
		name     string
		peerName string
	}{
		{name: "newline", peerName: "\n"},
		{name: "carriage return", peerName: "\r"},
		{name: "config injection payload", peerName: "x\n[Interface]\nPostUp = id"},
		{name: "crlf", peerName: "a\r\nb"},
		{name: "nul byte", peerName: "a\x00b"},
		{name: "c1 control", peerName: "line\u0085sep"},
	}
	const (
		publicKey = "pk-guest-legacy-0000000000000000000000="
		ip        = "10.200.200.200"
	)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			malicious := []types.Peer{{
				Name:        tc.peerName,
				IPAddress:   ip,
				PublicKey:   publicKey,
				Status:      "active",
				NetworkRole: types.RoleGuest,
			}}
			got := renderWg0Conf(t, malicious)

			sanitized := sanitizePeerName(tc.peerName)
			equivalent := []types.Peer{{
				Name:        sanitized,
				IPAddress:   ip,
				PublicKey:   publicKey,
				Status:      "active",
				NetworkRole: types.RoleGuest,
			}}
			want := renderWg0Conf(t, equivalent)
			if got != want {
				t.Fatalf("malicious name %q rendered differently from sanitized name %q;\ngot:\n%s\nwant:\n%s", tc.peerName, sanitized, got, want)
			}

			// The peer itself must still be emitted.
			if !strings.Contains(got, "PublicKey = "+publicKey) {
				t.Fatalf("peer missing from wg0.conf: %q", got)
			}
			if !strings.Contains(got, "AllowedIPs = "+ip+"/32") {
				t.Fatalf("peer AllowedIPs missing from wg0.conf: %q", got)
			}
			if n := strings.Count(got, "[Peer]"); n != 1 {
				t.Fatalf("[Peer] count = %d, want 1: %q", n, got)
			}
			// No extra section header may be injected.
			if strings.Contains(got, "\n[Interface]") {
				t.Fatalf("injected [Interface] section found: %q", got)
			}
			// Only newlines may remain as control runes, and every PostUp line
			// must be the template's own iptables line.
			for _, r := range got {
				if unicode.IsControl(r) && r != '\n' {
					t.Fatalf("control rune %U survived into wg0.conf", r)
				}
			}
			for _, line := range strings.Split(got, "\n") {
				if strings.HasPrefix(line, "PostUp") && !strings.HasPrefix(line, "PostUp = iptables ") {
					t.Fatalf("injected PostUp line found: %q", line)
				}
			}
		})
	}
}
