package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"openward/src/db"
	"openward/src/firewall"
	"openward/src/host"
	"openward/src/hostcmd"
	"openward/src/mcpserver"
	"openward/src/middlewares"
	"openward/src/routers"
	"openward/src/services"
	"openward/src/utils"
	"os"
	"strconv"
	"time"
)

// defaultListenAddr is the API listen address when OPENWARD_LISTEN_ADDR is
// empty or unset.
const defaultListenAddr = ":4444"

// version is stamped at build time with -ldflags "-X main.version=v0.4.2".
var version = "dev"

func main() {
	if showVersion(os.Args[1:]) {
		fmt.Println(version)
		return
	}
	if err := utils.InitSecret(); err != nil {
		log.Fatal(err)
	}
	if _, err := utils.InitTokenTTL(); err != nil {
		log.Printf("WARNING: %v", err)
	}
	addr, err := listenAddrFromEnv(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	if err := utils.InitWireGuard(); err != nil {
		log.Fatal(err)
	}
	middlewares.WarnIfInsecureLocal()

	myDB, err := db.InitDB()
	if err != nil {
		log.Fatalf("Could not connect to database: %v", err)
	}
	defer myDB.SQL.Close()

	if err := myDB.Users.CreateTable(); err != nil {
		log.Fatalf("Could not create users table: %v", err)
	}
	if err := myDB.Peers.CreateTable(); err != nil {
		log.Fatalf("Could not create peers table: %v", err)
	}
	if err := myDB.Peers.PurgeClientConfigs(); err != nil {
		log.Fatalf("Could not remove stored device configs: %v", err)
	}
	if err := myDB.EndpointIPs.CreateTable(); err != nil {
		log.Fatalf("Could not create peer endpoint IPs table: %v", err)
	}
	if err := myDB.Settings.CreateTable(); err != nil {
		log.Fatalf("Could not create settings tables: %v", err)
	}
	if err := myDB.Users.SeedBootstrapAdmin(); err != nil {
		log.Fatalf("Could not seed bootstrap admin: %v", err)
	}

	router := routers.CreateRouter(myDB)
	router.RegisterRouter()
	router.Metrics.Register(firewall.NewCollector(hostcmd.ExecRunner{}))
	registerHostMetrics(router, myDB)
	startMCP(myDB)

	srv := newHTTPServer(addr, router.Handler())
	fmt.Println("server starting on port", srv.Addr)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

// registerHostMetrics registers the host, service and WireGuard state
// collectors on the private metrics registry.
func registerHostMetrics(router *routers.TypeRouter, app *db.AppDB) {
	router.Metrics.Register(host.NewProcCollector(host.ProcOptions{}))
	router.Metrics.Register(host.NewDiskCollector(host.DiskOptions{Mounts: host.MountsFromEnv(os.Getenv)}))
	serviceCollector, err := host.NewServiceCollector(hostcmd.ExecRunner{}, host.DefaultServiceUnits)
	if err != nil {
		log.Printf("host service metrics disabled: %v", err)
	} else {
		router.Metrics.Register(serviceCollector)
	}
	peerService := services.NewPeerService(app.Peers)
	router.Metrics.Register(host.NewWGStateCollector(
		func() (int, error) {
			peers, err := app.Peers.GetActivePeers()
			return len(peers), err
		},
		func() (int, error) {
			live, err := peerService.LivePeerStats()
			return len(live), err
		},
	))
}

// startMCP starts the optional read-only MCP server. Any configuration or bind
// failure is logged and never stops the dashboard API.
func startMCP(app *db.AppDB) {
	cfg, err := mcpserver.ConfigFromEnv(os.Getenv)
	if err != nil {
		log.Printf("MCP server disabled: %v", err)
		return
	}
	if !cfg.Enabled {
		return
	}
	mcpServer, err := mcpserver.New(cfg, mcpserver.NewDeps(app), version)
	if err != nil {
		log.Printf("MCP server disabled: %v", err)
		return
	}
	listener, err := mcpServer.Listen()
	if err != nil {
		log.Printf("MCP server disabled: %v", err)
		return
	}
	go func() {
		if err := mcpServer.Serve(listener); err != nil {
			log.Printf("MCP server stopped: %v", err)
		}
	}()
}

// showVersion reports whether -version was requested. It runs before any
// config, database or WireGuard code.
func showVersion(args []string) bool {
	flags := flag.NewFlagSet("openward", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	show := flags.Bool("version", false, "print the version and exit")
	_ = flags.Parse(args)
	return *show
}

// listenAddrFromEnv returns the API listen address from OPENWARD_LISTEN_ADDR,
// or defaultListenAddr when it is empty. The value must be host:port (the host
// may be empty) with a numeric port between 1 and 65535.
func listenAddrFromEnv(getenv func(string) string) (string, error) {
	raw := getenv("OPENWARD_LISTEN_ADDR")
	if raw == "" {
		return defaultListenAddr, nil
	}
	if err := validateListenAddr(raw); err != nil {
		return "", fmt.Errorf("OPENWARD_LISTEN_ADDR %q is invalid: %w", raw, err)
	}
	return raw, nil
}

func validateListenAddr(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		return errors.New("port must be numeric")
	}
	if n < 1 || n > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	return nil
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}
