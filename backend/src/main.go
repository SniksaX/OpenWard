package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"openward/src/db"
	"openward/src/firewall"
	"openward/src/hostcmd"
	"openward/src/mcpserver"
	"openward/src/middlewares"
	"openward/src/routers"
	"openward/src/utils"
	"os"
	"time"
)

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
	if err := myDB.Users.SeedBootstrapAdmin(); err != nil {
		log.Fatalf("Could not seed bootstrap admin: %v", err)
	}

	router := routers.CreateRouter(myDB)
	router.RegisterRouter()
	router.Metrics.Register(firewall.NewCollector(hostcmd.ExecRunner{}))
	startMCP(myDB)

	srv := newHTTPServer(middlewares.CORS(router.RouterMux))
	fmt.Println("server starting on port", srv.Addr)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

// startMCP starts the optional read-only MCP server. Any configuration or bind
// failure is logged and never stops the dashboard API on :4444.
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

func newHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              ":4444",
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}
