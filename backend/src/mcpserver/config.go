// Package mcpserver exposes a read-only Model Context Protocol server over
// streamable HTTP. It never writes to the database, the WireGuard interface or
// the filesystem.
package mcpserver

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// DefaultAddr is the MCP listener address used when MCP_ADDR is empty.
	DefaultAddr = "10.200.200.1:4445"
	// MinTokenLength is the minimum accepted MCP_TOKEN length in characters.
	MinTokenLength = 32
)

// ErrShortToken is returned when MCP_TOKEN is present but too short.
var ErrShortToken = errors.New("MCP_TOKEN must be at least 32 characters")

// Config is the validated MCP server configuration.
type Config struct {
	Enabled bool
	Token   string
	Addr    string
}

// ConfigFromEnv reads MCP_TOKEN and MCP_ADDR. A missing token disables the
// server silently. A short token or an invalid address returns an error and a
// disabled configuration. The token is never included in returned errors.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	token := getenv("MCP_TOKEN")
	if token == "" {
		return Config{}, nil
	}
	if utf8.RuneCountInString(token) < MinTokenLength {
		return Config{}, ErrShortToken
	}

	addr := strings.TrimSpace(getenv("MCP_ADDR"))
	if addr == "" {
		addr = DefaultAddr
	}
	if err := ValidateAddr(addr); err != nil {
		return Config{}, err
	}

	return Config{Enabled: true, Token: token, Addr: addr}, nil
}

var allowedNets = func() []*net.IPNet {
	out := make([]*net.IPNet, 0, 2)
	for _, cidr := range []string{"127.0.0.0/8", "10.200.200.0/24"} {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			panic(err)
		}
		out = append(out, network)
	}
	return out
}()

// ValidateAddr rejects wildcard, empty host, non-IP and any address outside
// 127.0.0.0/8 or 10.200.200.0/24.
func ValidateAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid MCP_ADDR %q: %w", addr, err)
	}
	if host == "" {
		return fmt.Errorf("invalid MCP_ADDR %q: empty host", addr)
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return fmt.Errorf("invalid MCP_ADDR %q: port must be 1-65535", addr)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("invalid MCP_ADDR %q: host must be an IP address", addr)
	}
	if ip.IsUnspecified() {
		return fmt.Errorf("invalid MCP_ADDR %q: wildcard addresses are not allowed", addr)
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return fmt.Errorf("invalid MCP_ADDR %q: address must be in 127.0.0.0/8 or 10.200.200.0/24", addr)
	}
	for _, network := range allowedNets {
		if network.Contains(ip4) {
			return nil
		}
	}
	return fmt.Errorf("invalid MCP_ADDR %q: address must be in 127.0.0.0/8 or 10.200.200.0/24", addr)
}
