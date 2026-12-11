package mcpserver

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/wgctrl"

	"openward/src/db"
	"openward/src/services"
	"openward/src/stats"
)

// WireGuardStatus is the read-only kernel view used by wg_status.
type WireGuardStatus struct {
	Up             bool
	ListenPort     int
	PublicKey      string
	PeerPublicKeys []string
}

// WireGuardSource reads the live WireGuard interface.
type WireGuardSource interface {
	Status() (WireGuardStatus, error)
}

// PeerKeysSource reads the active peer public keys from the database.
type PeerKeysSource interface {
	ActivePeerKeys() ([]string, error)
}

// Process is the read-only process row exposed by top_processes.
type Process struct {
	PID      int
	Name     string
	RSSBytes uint64
}

// UptimeLoad is the read-only system load snapshot.
type UptimeLoad struct {
	UptimeSeconds float64 `json:"uptime_seconds"`
	Load1         float64 `json:"load1"`
	Load5         float64 `json:"load5"`
	Load15        float64 `json:"load15"`
}

// DiskUsage is the read-only statfs snapshot.
type DiskUsage struct {
	Path        string  `json:"path"`
	TotalBytes  uint64  `json:"total_bytes"`
	FreeBytes   uint64  `json:"free_bytes"`
	UsedBytes   uint64  `json:"used_bytes"`
	UsedPercent float64 `json:"used_percent"`
}

// ProcFS reads fixed /proc entries. It never accepts a caller supplied path.
type ProcFS interface {
	MemInfo() (string, error)
	TopByRSS(limit int) ([]Process, error)
	UptimeLoad() (UptimeLoad, error)
}

// DiskSource reads the fixed root filesystem usage.
type DiskSource interface {
	Statfs(path string) (DiskUsage, error)
}

// Runner runs one fixed argv. It never uses a shell.
type Runner interface {
	Run(ctx context.Context, argv []string) ([]byte, error)
}

// SnapshotSource returns the read-only peer snapshot.
type SnapshotSource interface {
	Snapshot() (stats.Snapshot, error)
}

// Deps are the injected external dependencies of the MCP server.
type Deps struct {
	Stats     SnapshotSource
	WireGuard WireGuardSource
	PeerKeys  PeerKeysSource
	Proc      ProcFS
	Disk      DiskSource
	Runner    Runner
}

// NewDeps builds the production dependencies from the application database.
func NewDeps(app *db.AppDB) Deps {
	peerService := services.NewPeerService(app.Peers)
	return Deps{
		Stats:     stats.Collector{Peers: app.Peers, Live: peerService},
		WireGuard: wgctrlSource{interfaceName: "wg0"},
		PeerKeys:  peerKeysSource{repo: app.Peers},
		Proc:      osProcSource{root: "/proc"},
		Disk:      osDiskSource{},
		Runner:    execRunner{},
	}
}

type wgctrlSource struct {
	interfaceName string
}

func (s wgctrlSource) Status() (WireGuardStatus, error) {
	client, err := wgctrl.New()
	if err != nil {
		return WireGuardStatus{}, fmt.Errorf("wgctrl unavailable: %w", err)
	}
	defer client.Close()

	device, err := client.Device(s.interfaceName)
	if err != nil {
		return WireGuardStatus{Up: false}, nil
	}

	status := WireGuardStatus{
		Up:         true,
		ListenPort: device.ListenPort,
		PublicKey:  device.PublicKey.String(),
	}
	for _, peer := range device.Peers {
		status.PeerPublicKeys = append(status.PeerPublicKeys, peer.PublicKey.String())
	}
	sort.Strings(status.PeerPublicKeys)
	return status, nil
}

type peerKeysSource struct {
	repo *db.PeersRepo
}

func (s peerKeysSource) ActivePeerKeys() ([]string, error) {
	peers, err := s.repo.GetActivePeers()
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(peers))
	for _, peer := range peers {
		keys = append(keys, peer.PublicKey)
	}
	sort.Strings(keys)
	return keys, nil
}

type osProcSource struct {
	root string
}

func (s osProcSource) MemInfo() (string, error) {
	body, err := os.ReadFile(filepath.Join(s.root, "meminfo"))
	if err != nil {
		return "", err
	}
	return string(body), nil
}

func (s osProcSource) UptimeLoad() (UptimeLoad, error) {
	uptimeBody, err := os.ReadFile(filepath.Join(s.root, "uptime"))
	if err != nil {
		return UptimeLoad{}, err
	}
	uptimeFields := strings.Fields(string(uptimeBody))
	if len(uptimeFields) == 0 {
		return UptimeLoad{}, fmt.Errorf("unexpected %s/uptime content", s.root)
	}
	uptime, err := strconv.ParseFloat(uptimeFields[0], 64)
	if err != nil {
		return UptimeLoad{}, fmt.Errorf("parse uptime: %w", err)
	}

	loadBody, err := os.ReadFile(filepath.Join(s.root, "loadavg"))
	if err != nil {
		return UptimeLoad{}, err
	}
	loadFields := strings.Fields(string(loadBody))
	if len(loadFields) < 3 {
		return UptimeLoad{}, fmt.Errorf("unexpected %s/loadavg content", s.root)
	}
	values := make([]float64, 3)
	for i := 0; i < 3; i++ {
		value, err := strconv.ParseFloat(loadFields[i], 64)
		if err != nil {
			return UptimeLoad{}, fmt.Errorf("parse loadavg: %w", err)
		}
		values[i] = value
	}
	return UptimeLoad{UptimeSeconds: uptime, Load1: values[0], Load5: values[1], Load15: values[2]}, nil
}

func (s osProcSource) TopByRSS(limit int) ([]Process, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	pageSize := uint64(os.Getpagesize())
	processes := make([]Process, 0, 64)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		comm, err := os.ReadFile(filepath.Join(s.root, entry.Name(), "comm"))
		if err != nil {
			continue
		}
		statm, err := os.ReadFile(filepath.Join(s.root, entry.Name(), "statm"))
		if err != nil {
			continue
		}
		fields := strings.Fields(string(statm))
		if len(fields) < 2 {
			continue
		}
		residentPages, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		processes = append(processes, Process{
			PID:      pid,
			Name:     strings.TrimSpace(string(comm)),
			RSSBytes: residentPages * pageSize,
		})
	}

	sort.Slice(processes, func(i, j int) bool {
		if processes[i].RSSBytes != processes[j].RSSBytes {
			return processes[i].RSSBytes > processes[j].RSSBytes
		}
		return processes[i].PID < processes[j].PID
	})
	if limit > 0 && len(processes) > limit {
		processes = processes[:limit]
	}
	return processes, nil
}

type osDiskSource struct{}

func (osDiskSource) Statfs(path string) (DiskUsage, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return DiskUsage{}, err
	}
	blockSize := uint64(stat.Bsize)
	total := stat.Blocks * blockSize
	free := stat.Bavail * blockSize
	used := total - uint64(stat.Bfree)*blockSize
	usage := DiskUsage{Path: path, TotalBytes: total, FreeBytes: free, UsedBytes: used}
	if total > 0 {
		usage.UsedPercent = float64(used) / float64(total) * 100
	}
	return usage, nil
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, argv []string) ([]byte, error) {
	if len(argv) == 0 {
		return nil, fmt.Errorf("empty command")
	}
	return exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
}
