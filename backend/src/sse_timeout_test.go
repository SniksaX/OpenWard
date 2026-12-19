package main

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"openward/src/controllers"
	"openward/src/middlewares"
	"openward/src/services"
)

// TestSSESurvivesShortReadTimeout ensures ReadTimeout only bounds request
// reading, not response streaming: a real server with a very short ReadTimeout
// must keep an SSE response alive well past that timeout.
func TestSSESurvivesShortReadTimeout(t *testing.T) {
	t.Setenv("APP_ENV", "dev")

	store := middlewares.NewStreamTokenStore()
	ctrl := &controllers.PeersController{Service: services.NewPeerService(nil)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/streamStats", middlewares.RequireStreamToken(store, ctrl.StreamLiveStats))

	const readTimeout = 100 * time.Millisecond
	srv := newHTTPServer(defaultListenAddr, mux)
	srv.ReadTimeout = readTimeout

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	token, err := store.Issue()
	if err != nil {
		t.Fatalf("issue stream token: %v", err)
	}

	client := &http.Client{Timeout: 10 * time.Second}
	start := time.Now()
	resp, err := client.Get(fmt.Sprintf("http://%s/api/streamStats?token=%s", ln.Addr().String(), url.QueryEscape(token)))
	if err != nil {
		t.Fatalf("GET streamStats: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	type readResult struct {
		line string
		at   time.Time
		err  error
	}
	lines := make(chan readResult, 32)
	go func() {
		reader := bufio.NewReader(resp.Body)
		for {
			line, err := reader.ReadString('\n')
			lines <- readResult{line: line, at: time.Now(), err: err}
			if err != nil {
				return
			}
		}
	}()

	// The stream emits one data frame per second; wait for three frames so the
	// last one is well past ReadTimeout.
	const wantFrames = 3
	deadline := time.After(8 * time.Second)
	frames := 0
	var lastFrameAt time.Time
	for frames < wantFrames {
		select {
		case <-deadline:
			t.Fatalf("timed out after %s waiting for SSE frames (got %d)", time.Since(start), frames)
		case res := <-lines:
			if res.err != nil {
				t.Fatalf("SSE connection failed after %s with %d frames: %v", res.at.Sub(start), frames, res.err)
			}
			if strings.HasPrefix(strings.TrimSpace(res.line), "data: ") {
				frames++
				lastFrameAt = res.at
			}
		}
	}

	if elapsed := lastFrameAt.Sub(start); elapsed <= 5*readTimeout {
		t.Fatalf("last SSE frame arrived after %s, not well past ReadTimeout %s", elapsed, readTimeout)
	}
}
