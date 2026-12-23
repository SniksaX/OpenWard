package services

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"time"

	"openward/src/db"
	"openward/src/types"

	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

type PeerService struct {
	Repo *db.PeersRepo
}

func NewPeerService(repo *db.PeersRepo) *PeerService {
	return &PeerService{Repo: repo}
}

func (s *PeerService) CreatePeer(req types.CreatePeer, passphrase string) (string, error) {
	if err := validateCreatePeer(req); err != nil {
		return "", err
	}

	publicKey, err := parseDevicePublicKey(req.PublicKey)
	if err != nil {
		return "", err
	}

	dnsString := "1.1.1.1, 1.0.0.1"
	if req.UseAdguard {
		dnsString = "10.200.200.1"
	}

	allowedIpsString := "10.200.200.0/24"
	if req.FullTunnel {
		allowedIpsString = "0.0.0.0/0, ::/0"
	}

	serverPublicKey := os.Getenv("WG_SERVER_PUBLIC_KEY")
	serverEndpoint := os.Getenv("WG_SERVER_ENDPOINT")

	newPeer, err := s.Repo.AllocateAndInsertPeer(req.NetworkRole, publicKey.String(), func(allocatedIP string) types.Peer {
		return types.Peer{
			UserID:        req.UserID,
			Name:          req.Name,
			IPAddress:     allocatedIP,
			Status:        "active",
			DeviceType:    req.DeviceType,
			NetworkRole:   req.NetworkRole,
			LastHandshake: 0,
			TransferRX:    0,
			TransferTX:    0,
			CreatedAt:     time.Now(),
		}
	})
	if err != nil {
		return "", fmt.Errorf("failed to allocate IP and save peer: %w", err)
	}

	if os.Getenv("APP_ENV") == "dev" {
		fmt.Printf("[DEV MODE] Skipping kernel wgctrl update for peer: %s\n", req.Name)
	} else {
		err = s.applyPeerLive("wg0", publicKey, newPeer.IPAddress)
		if err != nil {
			if delErr := s.Repo.DeletePeerByPublicKey(publicKey.String()); delErr != nil {
				return "", fmt.Errorf("failed to apply peer to live interface: %v (also failed to roll back DB row: %v)", err, delErr)
			}
			return "", fmt.Errorf("failed to apply peer to live interface: %v", err)
		}
	}

	if err := s.Repo.AddPeerEvent(publicKey.String(), "created", fmt.Sprintf("name=%s ip=%s", req.Name, newPeer.IPAddress)); err != nil {
		fmt.Printf("Warning: Peer added, but event log failed: %v\n", err)
	}

	err = SyncWgConfig(s.Repo)
	if err != nil {
		fmt.Printf("Warning: Live peer added, but config sync failed: %v\n", err)
	}

	// The browser holds the private key and replaces the placeholder itself.
	return fmt.Sprintf(`[Interface]
PrivateKey = <PRIVATE_KEY>
Address = %s/24
DNS = %s

[Peer]
PublicKey = %s
Endpoint = %s
AllowedIPs = %s
PersistentKeepalive = 25`, newPeer.IPAddress, dnsString, serverPublicKey, serverEndpoint, allowedIpsString), nil
}

// ErrInvalidPublicKey is returned when the device public key is refused.
var ErrInvalidPublicKey = errors.New("public_key must be the base64 WireGuard public key of the device")

// parseDevicePublicKey accepts only the canonical base64 form of 32 bytes that
// are neither all zero nor the server public key.
func parseDevicePublicKey(encoded string) (wgtypes.Key, error) {
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(raw) != wgtypes.KeyLen {
		return wgtypes.Key{}, ErrInvalidPublicKey
	}
	key := wgtypes.Key(raw)
	// The decoder skips line breaks, so only an exact round trip is canonical.
	if key.String() != encoded || key == (wgtypes.Key{}) {
		return wgtypes.Key{}, ErrInvalidPublicKey
	}
	if server, err := wgtypes.ParseKey(os.Getenv("WG_SERVER_PUBLIC_KEY")); err == nil && key == server {
		return wgtypes.Key{}, ErrInvalidPublicKey
	}
	if private, err := wgtypes.ParseKey(os.Getenv("WG_SERVER_PRIVATE_KEY")); err == nil && key == private.PublicKey() {
		return wgtypes.Key{}, ErrInvalidPublicKey
	}
	return key, nil
}

// peerNamePattern allows unicode letters, unicode numbers, space, dot,
// underscore, apostrophe and hyphen, capped at 100 characters (runes).
// Control characters are rejected so a peer name cannot inject lines into the
// generated wg0.conf.
var peerNamePattern = regexp.MustCompile(`^[\p{L}\p{N} ._'-]{1,100}$`)

func validateCreatePeer(req types.CreatePeer) error {
	if !peerNamePattern.MatchString(req.Name) {
		return errors.New("name must be 1-100 characters: unicode letters, digits, space, dot, underscore, apostrophe or hyphen")
	}
	if !types.ValidDeviceType(req.DeviceType) {
		return errors.New("invalid device type")
	}
	if !types.ValidNetworkRole(req.NetworkRole) {
		return errors.New("invalid network role")
	}
	return nil
}

func (s *PeerService) applyPeerLive(interfaceName string, pubKey wgtypes.Key, allowedIP string) error {
	client, err := wgctrl.New()
	if err != nil {
		return fmt.Errorf("failed to open wgctrl: %v", err)
	}
	defer client.Close()

	_, ipNet, err := net.ParseCIDR(allowedIP + "/32")
	if err != nil {
		return fmt.Errorf("invalid IP format: %v", err)
	}

	peerConfig := wgtypes.PeerConfig{
		PublicKey:         pubKey,
		AllowedIPs:        []net.IPNet{*ipNet},
		ReplaceAllowedIPs: true,
	}

	deviceConfig := wgtypes.Config{
		Peers: []wgtypes.PeerConfig{peerConfig},
	}

	return client.ConfigureDevice(interfaceName, deviceConfig)
}

func (s *PeerService) GetLiveStats(client *wgctrl.Client) ([]types.LivePeerStats, error) {
	var liveStats []types.LivePeerStats

	if os.Getenv("APP_ENV") == "dev" {

		now := time.Now().Unix()
		mockRX := uint64(1000000 + (now%10)*50000)
		mockTX := uint64(2000000 + (now%10)*80000)

		liveStats = append(liveStats, types.LivePeerStats{
			PublicKey:     "mock_public_key_for_dev_mode=",
			Endpoint:      "203.0.113.5:51820",
			LastHandshake: now - 5,
			TransferRX:    mockRX,
			TransferTX:    mockTX,
		})
		return liveStats, nil
	}

	if client == nil {
		return nil, fmt.Errorf("wgctrl client is required")
	}

	device, err := client.Device("wg0")
	if err != nil {
		return nil, fmt.Errorf("failed to get wg0 device: %v", err)
	}

	for _, p := range device.Peers {
		endpoint := ""
		if p.Endpoint != nil {
			endpoint = p.Endpoint.String()
		}

		var lastHandshakeUnix int64 = 0
		isOnline := false
		if !p.LastHandshakeTime.IsZero() {
			lastHandshakeUnix = p.LastHandshakeTime.Unix()
			if time.Now().Unix()-lastHandshakeUnix < 180 {
				isOnline = true
			}
		}

		stat := types.LivePeerStats{
			PublicKey:     p.PublicKey.String(),
			Endpoint:      endpoint,
			LastHandshake: lastHandshakeUnix,
			TransferRX:    uint64(p.ReceiveBytes),
			TransferTX:    uint64(p.TransmitBytes),
			IsOnline:      isOnline, // Send the bool to frontend
			LatencyMs:     0.0,      // Ready for future ping implementation
		}
		liveStats = append(liveStats, stat)
	}

	return liveStats, nil
}

// LivePeerStats returns the current kernel peer stats through a fresh wgctrl
// client. In dev mode it returns the mock stats. It is read-only: it never
// writes to the database.
func (s *PeerService) LivePeerStats() ([]types.LivePeerStats, error) {
	var client *wgctrl.Client
	if os.Getenv("APP_ENV") != "dev" {
		c, err := wgctrl.New()
		if err != nil {
			return nil, fmt.Errorf("failed to open wgctrl: %v", err)
		}
		defer c.Close()
		client = c
	}
	return s.GetLiveStats(client)
}

func (s *PeerService) RevokePeer(publicKey string) error {
	status, err := s.Repo.GetPeerStatus(publicKey)
	if err != nil {
		return fmt.Errorf("failed to look up peer: %v", err)
	}
	if status == "revoked" {
		return errors.New("peer is already revoked")
	}

	if os.Getenv("APP_ENV") == "dev" {
		fmt.Printf("[DEV MODE] Skipping kernel removal for peer: %s\n", publicKey)
	} else {
		err := s.removePeerLive("wg0", publicKey)
		if err != nil {
			return fmt.Errorf("failed to remove peer from live kernel: %v", err)
		}
	}

	err = s.Repo.RevokePeer(publicKey)
	if err != nil {
		return fmt.Errorf("failed to revoke peer in database: %v", err)
	}

	if err := s.Repo.AddPeerEvent(publicKey, "revoked", ""); err != nil {
		fmt.Printf("Warning: Peer revoked, but event log failed: %v\n", err)
	}

	err = SyncWgConfig(s.Repo)
	if err != nil {
		fmt.Printf("Warning: Peer revoked, but config sync failed: %v\n", err)
	}

	return nil
}

func (s *PeerService) removePeerLive(interfaceName string, pubKeyStr string) error {
	client, err := wgctrl.New()
	if err != nil {
		return err
	}
	defer client.Close()

	pubKey, err := wgtypes.ParseKey(pubKeyStr)
	if err != nil {
		return err
	}

	peerConfig := wgtypes.PeerConfig{
		PublicKey: pubKey,
		Remove:    true,
	}

	deviceConfig := wgtypes.Config{
		Peers: []wgtypes.PeerConfig{peerConfig},
	}

	return client.ConfigureDevice(interfaceName, deviceConfig)
}

func (s *PeerService) GetPeerConfigString(publicKey string) (string, error) {
	config, err := s.Repo.GetPeerConfig(publicKey)
	if err != nil {
		return "", fmt.Errorf("failed to locate config in database: %v", err)
	}

	if config == "" {
		return "", fmt.Errorf("no config was stored for this peer")
	}

	return config, nil
}
