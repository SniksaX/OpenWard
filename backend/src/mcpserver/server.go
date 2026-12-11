package mcpserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	toolInputSchema   = `{"type":"object","properties":{},"additionalProperties":false}`
	maxBodyBytes      = 64 << 10
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 20 * time.Second
	idleTimeout       = 120 * time.Second
)

type toolFunc func(context.Context) (*mcp.CallToolResult, error)

// Server is a read-only MCP server and its hardened HTTP handler.
type Server struct {
	mcpServer *mcp.Server
	handler   http.Handler
	http      *http.Server
	addr      string
	tokenHash [sha256.Size]byte
	tools     map[string]toolFunc
}

// New builds the MCP server and its HTTP handler. version is reported to MCP
// clients. No network listener is opened until Listen or Serve is called.
func New(cfg Config, deps Deps, version string) (*Server, error) {
	if !cfg.Enabled {
		return nil, errors.New("mcp server is disabled")
	}
	if err := ValidateAddr(cfg.Addr); err != nil {
		return nil, err
	}

	s := &Server{
		addr:      cfg.Addr,
		tokenHash: sha256.Sum256([]byte(cfg.Token)),
		tools:     make(map[string]toolFunc, 7),
	}
	s.mcpServer = mcp.NewServer(&mcp.Implementation{
		Name:    "openward",
		Title:   "OpenWard",
		Version: version,
	}, nil)
	registerTools(s, deps)

	mcpHandler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return s.mcpServer },
		&mcp.StreamableHTTPOptions{
			Stateless:           true,
			MaxRequestBodyBytes: maxBodyBytes,
		},
	)

	mux := http.NewServeMux()
	mux.Handle("/mcp", limitBody(requireAuth(s.tokenHash, mcpHandler)))
	s.handler = mux
	s.http = &http.Server{
		Addr:              cfg.Addr,
		Handler:           s.handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
	}
	return s, nil
}

// Handler returns the authenticated MCP HTTP handler.
func (s *Server) Handler() http.Handler {
	return s.handler
}

// Addr returns the configured listener address.
func (s *Server) Addr() string {
	return s.addr
}

// Listen opens the configured TCP listener.
func (s *Server) Listen() (net.Listener, error) {
	return net.Listen("tcp", s.addr)
}

// Serve serves the MCP handler on the listener until it is closed.
func (s *Server) Serve(listener net.Listener) error {
	return s.http.Serve(listener)
}

// Shutdown gracefully closes the MCP HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.http.Shutdown(ctx)
}

func (s *Server) addTool(name, title, description string, handler toolFunc) {
	if _, exists := s.tools[name]; exists {
		panic("mcpserver: duplicate tool " + name)
	}
	s.tools[name] = handler
	s.mcpServer.AddTool(&mcp.Tool{
		Name:        name,
		Title:       title,
		Description: description,
		InputSchema: json.RawMessage(toolInputSchema),
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:   true,
			IdempotentHint: true,
		},
	}, func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return handler(ctx)
	})
}

// requireAuth enforces both factors on every request: an admin-zone source
// address and a constant-time bearer token comparison.
func requireAuth(tokenHash [sha256.Size]byte, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !adminSource(r.RemoteAddr) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		token, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		got := sha256.Sum256([]byte(token))
		if subtle.ConstantTimeCompare(got[:], tokenHash[:]) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// adminSource only reads RemoteAddr. X-Forwarded-For is never consulted and
// the APP_ENV dev bypass of the dashboard does not apply here.
func adminSource(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	ip4 := ip.To4()
	if ip4 == nil || ip4[0] != 10 || ip4[1] != 200 || ip4[2] != 200 {
		return false
	}
	return ip4[3] >= 2 && ip4[3] <= 15
}

func bearerToken(header string) (string, bool) {
	const prefix = "Bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(header[len(prefix):])
	if token == "" {
		return "", false
	}
	return token, true
}

func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}
