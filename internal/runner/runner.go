package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/bright503/quota-opener/internal/config"
)

const outputLimit = 4096

type CommandSpec struct {
	Command  string
	Args     []string
	Stdin    string
	HasStdin bool
}

type Options struct {
	DryRun    bool
	LookupEnv func(string) string
	Logger    io.Writer
	KillGrace time.Duration
}

type Result struct {
	Timestamp  time.Time `json:"timestamp"`
	Job        string    `json:"job"`
	Provider   string    `json:"provider"`
	Status     string    `json:"status"`
	Command    string    `json:"command"`
	OK         bool      `json:"ok"`
	Code       *int      `json:"code"`
	TimedOut   bool      `json:"timedOut"`
	DurationMs int64     `json:"durationMs"`
	Stdout     string    `json:"stdout"`
	Stderr     string    `json:"stderr"`
}

func BuildCommand(job config.Job, lookupEnv func(string) string) (CommandSpec, error) {
	if lookupEnv == nil {
		lookupEnv = os.Getenv
	}

	switch job.Provider {
	case "codex":
		command := lookupEnv("CODEX_BIN")
		if command == "" {
			command = "codex"
		}
		args := []string{"exec", "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only", "--color", "never"}
		if job.Model != "" {
			args = append(args, "-m", job.Model)
		}
		if job.Effort != "" {
			args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", job.Effort))
		}
		args = append(args, job.ExtraArgs...)
		args = append(args, "-")
		return CommandSpec{Command: command, Args: args, Stdin: job.Prompt, HasStdin: true}, nil

	case "agy":
		command := lookupEnv("AGY_BIN")
		if command == "" {
			command = "agy"
		}
		args := []string{"-p", job.Prompt, "--disable-slash-commands", "--print-timeout", fmt.Sprintf("%ds", job.TimeoutSeconds)}
		if job.Model != "" {
			args = append(args, "--model", job.Model)
		}
		if job.Effort != "" {
			args = append(args, "--effort", job.Effort)
		}
		args = append(args, job.ExtraArgs...)
		return CommandSpec{Command: command, Args: args}, nil

	default:
		return CommandSpec{}, fmt.Errorf("unsupported provider %q", job.Provider)
	}
}

var errJobTimeout = errors.New("job timed out")

func Run(ctx context.Context, job config.Job, opts Options) (result Result) {
	started := time.Now()
	result = Result{Job: job.Name, Provider: job.Provider, Status: "failed"}
	var stdout, stderr capture
	defer func() {
		if value := recover(); value != nil {
			result.Status = "failed"
			fmt.Fprint(&stderr, value)
		}
		result.Timestamp = time.Now().UTC()
		result.OK = result.Status == "success" || result.Status == "dry-run"
		result.TimedOut = result.Status == "timeout"
		result.DurationMs = time.Since(started).Milliseconds()
		result.Stdout = stdout.String()
		result.Stderr = stderr.String()
		writeLog(opts.Logger, result)
	}()

	spec, err := BuildCommand(job, opts.LookupEnv)
	if err != nil {
		fmt.Fprint(&stderr, err)
		return result
	}
	result.Command = spec.Command
	if opts.DryRun {
		result.Status = "dry-run"
		return result
	}
	if ctx.Err() != nil {
		result.Status = "aborted"
		return result
	}
	if job.TimeoutSeconds <= 0 {
		fmt.Fprint(&stderr, "invalid job timeout")
		return result
	}

	timeout := time.Duration(math.MaxInt64)
	if int64(job.TimeoutSeconds) <= math.MaxInt64/int64(time.Second) {
		timeout = time.Duration(job.TimeoutSeconds) * time.Second
	}
	jobCtx, cancel := context.WithTimeoutCause(ctx, timeout-time.Since(started), errJobTimeout)
	defer cancel()
	cancelStatus := func() string {
		if context.Cause(jobCtx) == errJobTimeout {
			return "timeout"
		}
		return "aborted"
	}

	cmd := exec.CommandContext(jobCtx, spec.Command, spec.Args...)
	if spec.HasStdin {
		cmd.Stdin = strings.NewReader(spec.Stdin)
	}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = opts.KillGrace
	if cmd.WaitDelay <= 0 {
		cmd.WaitDelay = time.Second
	}
	var stopped string
	// os/exec waits for Cancel before returning from Wait. WaitDelay supplies
	// the SIGKILL fallback and bounds waits on inherited I/O pipes.
	cmd.Cancel = func() error {
		err := cmd.Process.Signal(syscall.SIGTERM)
		if !errors.Is(err, os.ErrProcessDone) {
			stopped = cancelStatus()
		}
		return err
	}

	err = cmd.Run()
	if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() >= 0 {
		code := cmd.ProcessState.ExitCode()
		result.Code = &code
	}
	switch {
	case stopped != "":
		result.Status = stopped
	case jobCtx.Err() != nil && (errors.Is(err, jobCtx.Err()) || errors.Is(err, exec.ErrWaitDelay)):
		result.Status = cancelStatus()
	case err == nil:
		result.Status = "success"
	default:
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			fmt.Fprint(&stderr, err)
		}
	}
	return result
}

func writeLog(logger io.Writer, result Result) {
	// A failed log write must not change the process result.
	defer func() { _ = recover() }()
	if logger == nil {
		logger = os.Stdout
	}
	_ = json.NewEncoder(logger).Encode(result)
}

type capture struct {
	output    strings.Builder
	truncated bool
}

func (c *capture) Write(p []byte) (int, error) {
	n := min(len(p), outputLimit-c.output.Len())
	_, _ = c.output.Write(p[:n])
	c.truncated = c.truncated || n < len(p)
	return len(p), nil
}

func (c *capture) String() string {
	if c.truncated {
		return c.output.String() + "\n[truncated]"
	}
	return c.output.String()
}
