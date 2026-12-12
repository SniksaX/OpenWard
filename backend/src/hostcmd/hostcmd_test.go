package hostcmd

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestExecRunner(t *testing.T) {
	echoPath, err := exec.LookPath("echo")
	if err != nil {
		t.Skipf("echo not available: %v", err)
	}

	tests := []struct {
		name      string
		argv      []string
		maxOutput int
		timeout   time.Duration
		wantErr   error
		wantOut   string
	}{
		{
			name:      "fixed argv without shell expansion",
			argv:      []string{echoPath, "a b", "$(id)"},
			maxOutput: 1024,
			wantOut:   "a b $(id)\n",
		},
		{
			name:      "empty argv",
			argv:      nil,
			maxOutput: 1024,
			wantErr:   nil,
		},
		{
			name:      "missing command",
			argv:      []string{"openward-command-that-does-not-exist"},
			maxOutput: 1024,
			wantErr:   nil,
		},
		{
			name:      "output over cap",
			argv:      []string{echoPath, strings.Repeat("x", 4096)},
			maxOutput: 128,
			wantErr:   ErrOutputTooLarge,
		},
		{
			name:      "output under cap",
			argv:      []string{echoPath, "short"},
			maxOutput: 128,
			wantOut:   "short\n",
		},
		{
			name:      "caller timeout",
			argv:      []string{"sleep", "2"},
			maxOutput: 1024,
			timeout:   50 * time.Millisecond,
			wantErr:   nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tc.timeout)
				defer cancel()
			}
			start := time.Now()
			output, err := ExecRunner{}.Run(ctx, tc.argv, tc.maxOutput)
			elapsed := time.Since(start)

			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("error = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if tc.name == "empty argv" || tc.name == "missing command" || tc.name == "caller timeout" {
				if err == nil {
					t.Fatalf("expected an error for %q", tc.name)
				}
			} else {
				if err != nil {
					t.Fatalf("error = %v", err)
				}
				if string(output) != tc.wantOut {
					t.Fatalf("output = %q, want %q", output, tc.wantOut)
				}
			}
			if tc.name == "caller timeout" && elapsed > time.Second {
				t.Fatalf("timeout took %s", elapsed)
			}
		})
	}
}

func TestExecRunnerNoShell(t *testing.T) {
	echoPath, err := exec.LookPath("echo")
	if err != nil {
		t.Skipf("echo not available: %v", err)
	}
	output, err := ExecRunner{}.Run(context.Background(), []string{echoPath, "$(id)", "`id`", "a;b"}, 1024)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.TrimSpace(string(output)) != "$(id) `id` a;b" {
		t.Fatalf("shell metacharacters were interpreted: %q", output)
	}
}
