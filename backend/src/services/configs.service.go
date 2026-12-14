package services

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"text/template"
	"time"
	"unicode"

	"openward/src/db"
	"openward/src/host"
	"openward/src/types"
)

type wgTemplateData struct {
	ServerPrivateKey string
	EgressIface      string
	Admins           []types.Peer
	HiddenServers    []types.Peer
	SharedServers    []types.Peer
	Employees        []types.Peer
	Gamers           []types.Peer
	Guests           []types.Peer
}

const wgConfTemplate = `[Interface]
Address = 10.200.200.1/24
ListenPort = 51820
PrivateKey = {{.ServerPrivateKey}}

PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.200-10.200.200.254 -d 10.200.200.0/24 -m state --state NEW -j DROP
PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.150-10.200.200.199 -m iprange --dst-range 10.200.200.2-10.200.200.149 -m state --state NEW -j DROP
PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.150-10.200.200.199 -m iprange --dst-range 10.200.200.200-10.200.200.254 -m state --state NEW -j DROP
PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.100-10.200.200.149 -m iprange --dst-range 10.200.200.2-10.200.200.49 -m state --state NEW -j DROP
PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.100-10.200.200.149 -m iprange --dst-range 10.200.200.100-10.200.200.254 -m state --state NEW -j DROP
PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.16-10.200.200.99 -m iprange --dst-range 10.200.200.2-10.200.200.15 -m state --state NEW -j DROP
PostUp = iptables -I FORWARD -i %i -m iprange --src-range 10.200.200.16-10.200.200.99 -m iprange --dst-range 10.200.200.100-10.200.200.254 -m state --state NEW -j DROP
PostUp = iptables -A FORWARD -i %i -j ACCEPT
PostUp = iptables -t nat -A POSTROUTING -o {{.EgressIface}} -j MASQUERADE

PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.200-10.200.200.254 -d 10.200.200.0/24 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.150-10.200.200.199 -m iprange --dst-range 10.200.200.2-10.200.200.149 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.150-10.200.200.199 -m iprange --dst-range 10.200.200.200-10.200.200.254 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.100-10.200.200.149 -m iprange --dst-range 10.200.200.2-10.200.200.49 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.100-10.200.200.149 -m iprange --dst-range 10.200.200.100-10.200.200.254 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.16-10.200.200.99 -m iprange --dst-range 10.200.200.2-10.200.200.15 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -m iprange --src-range 10.200.200.16-10.200.200.99 -m iprange --dst-range 10.200.200.100-10.200.200.254 -m state --state NEW -j DROP
PostDown = iptables -D FORWARD -i %i -j ACCEPT
PostDown = iptables -t nat -D POSTROUTING -o {{.EgressIface}} -j MASQUERADE

# ---------------------------------------------------------
# PEERS
# ---------------------------------------------------------

# / 02-15 / #Admin
{{range .Admins}}
# --- {{.Name}} ---
[Peer]
PublicKey = {{.PublicKey}}
AllowedIPs = {{.IPAddress}}/32
{{end}}

# / 16-49 / #Hidden servers
{{range .HiddenServers}}
# --- {{.Name}} ---
[Peer]
PublicKey = {{.PublicKey}}
AllowedIPs = {{.IPAddress}}/32
{{end}}

# / 50-99 / #Shared servers
{{range .SharedServers}}
# --- {{.Name}} ---
[Peer]
PublicKey = {{.PublicKey}}
AllowedIPs = {{.IPAddress}}/32
{{end}}

# / 100-149 / #Employees
{{range .Employees}}
# --- {{.Name}} ---
[Peer]
PublicKey = {{.PublicKey}}
AllowedIPs = {{.IPAddress}}/32
{{end}}

# / 150-199 / #Gamers
{{range .Gamers}}
# --- {{.Name}} ---
[Peer]
PublicKey = {{.PublicKey}}
AllowedIPs = {{.IPAddress}}/32
{{end}}

# / 200-254 / #Guests
{{range .Guests}}
# --- {{.Name}} ---
[Peer]
PublicKey = {{.PublicKey}}
AllowedIPs = {{.IPAddress}}/32
{{end}}
`

// sanitizePeerName strips every unicode control rune (newline, carriage
// return, tab, NUL, C1 controls, ...) so a stored peer name can never inject
// lines into the generated wg0.conf.
func sanitizePeerName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
}

// syncWgConfigMu serializes the whole read-render-write-rename cycle so
// concurrent CreatePeer/RevokePeer requests cannot interleave temp files or
// publish a stale peer list.
var syncWgConfigMu sync.Mutex

func SyncWgConfig(repo *db.PeersRepo) (err error) {
	syncWgConfigMu.Lock()
	defer syncWgConfigMu.Unlock()
	defer func() {
		host.RecordWGConfigSync(err == nil, time.Now())
	}()

	peers, err := repo.GetActivePeers()
	if err != nil {
		return fmt.Errorf("failed to fetch peers for config: %v", err)
	}

	data := wgTemplateData{
		ServerPrivateKey: os.Getenv("WG_SERVER_PRIVATE_KEY"),
		EgressIface:      egressIface(),
	}

	for _, p := range peers {
		p.Name = sanitizePeerName(p.Name)
		switch p.NetworkRole {
		case types.RoleAdmin:
			data.Admins = append(data.Admins, p)
		case types.RoleHiddenServer:
			data.HiddenServers = append(data.HiddenServers, p)
		case types.RoleSharedServer:
			data.SharedServers = append(data.SharedServers, p)
		case types.RoleEmployee:
			data.Employees = append(data.Employees, p)
		case types.RoleGamer:
			data.Gamers = append(data.Gamers, p)
		case types.RoleGuest:
			data.Guests = append(data.Guests, p)
		}
	}

	tmpl, err := template.New("wg0").Parse(wgConfTemplate)
	if err != nil {
		return fmt.Errorf("failed to parse template: %v", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute template: %v", err)
	}

	targetFile := wgConfigPath()

	if os.Getenv("APP_ENV") == "dev" {
		fmt.Println("[DEV MODE] Writing config to local file:", targetFile)
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(targetFile), filepath.Base(targetFile)+".tmp-*")
	if err != nil {
		return fmt.Errorf("failed to create tmp config file: %v", err)
	}
	tmpName := tmpFile.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmpFile.Chmod(0600); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("failed to set tmp config permissions: %v", err)
	}
	if _, err := tmpFile.Write(buf.Bytes()); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("failed to write tmp config file: %v", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("failed to sync tmp config file: %v", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("failed to close tmp config file: %v", err)
	}

	if err := os.Rename(tmpName, targetFile); err != nil {
		return fmt.Errorf("failed to replace config file: %v", err)
	}
	tmpName = "" // renamed into place; nothing left to clean up

	return nil
}

func egressIface() string {
	if iface := os.Getenv("WG_EGRESS_IFACE"); iface != "" {
		return iface
	}
	return "ens3"
}

func wgConfigPath() string {
	if p := os.Getenv("WG_CONFIG_PATH"); p != "" {
		return p
	}
	if os.Getenv("APP_ENV") == "dev" {
		return filepath.Join(os.TempDir(), "openward-wg0.conf")
	}
	return "/etc/wireguard/wg0.conf"
}
