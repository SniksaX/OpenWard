// Package hostcmd runs fixed argument vectors without a shell.
package hostcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
)

// ErrOutputTooLarge is returned when a command writes more than the caller cap.
var ErrOutputTooLarge = errors.New("command output exceeds the allowed limit")

// Runner runs one fixed argument vector without a shell.
type Runner interface {
	// Run executes argv and returns stdout. The caller sets the timeout through
	// ctx. When maxOutput is greater than zero, Run kills the process and returns
	// ErrOutputTooLarge if stdout exceeds maxOutput bytes.
	Run(ctx context.Context, argv []string, maxOutput int) ([]byte, error)
}

// ExecRunner runs commands with os/exec and never invokes a shell.
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, argv []string, maxOutput int) ([]byte, error) {
	if len(argv) == 0 {
		return nil, errors.New("hostcmd: empty command")
	}

	command := exec.CommandContext(ctx, argv[0], argv[1:]...)
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("hostcmd: open stdout: %w", err)
	}
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("hostcmd: start %s: %w", argv[0], err)
	}

	var reader io.Reader = stdout
	if maxOutput > 0 {
		reader = io.LimitReader(stdout, int64(maxOutput)+1)
	}
	output, readErr := io.ReadAll(reader)
	if readErr != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		return nil, fmt.Errorf("hostcmd: read stdout: %w", readErr)
	}
	if maxOutput > 0 && len(output) > maxOutput {
		_ = command.Process.Kill()
		_ = command.Wait()
		return nil, ErrOutputTooLarge
	}
	if err := command.Wait(); err != nil {
		return nil, fmt.Errorf("hostcmd: run %s: %w", argv[0], err)
	}
	return output, nil
}
