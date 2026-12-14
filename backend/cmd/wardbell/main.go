// Command wardbell runs the Wardbell alert gate. Subcommand "once" evaluates
// one window and prints the JSON decision without posting anything; "serve"
// evaluates on an interval and posts to Alertmanager in shadow and active modes.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"openward/src/wardbell/service"
)

func main() {
	if len(os.Args) != 2 || (os.Args[1] != "serve" && os.Args[1] != "once") {
		fmt.Fprintln(os.Stderr, "usage: wardbell <serve|once>")
		os.Exit(2)
	}
	cfg, err := service.ConfigFromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "wardbell:", err)
		os.Exit(1)
	}
	gate, err := service.New(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "wardbell:", err)
		os.Exit(1)
	}
	switch os.Args[1] {
	case "once":
		decision, err := gate.Once(context.Background())
		if err != nil {
			fmt.Fprintln(os.Stderr, "wardbell:", err)
			os.Exit(1)
		}
		line, err := json.Marshal(decision)
		if err != nil {
			fmt.Fprintln(os.Stderr, "wardbell:", err)
			os.Exit(1)
		}
		fmt.Println(string(line))
	case "serve":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := gate.Serve(ctx, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "wardbell:", err)
			os.Exit(1)
		}
	}
}
