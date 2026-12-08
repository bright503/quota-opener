package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bright503/quota-opener/internal/config"
)

func testJob() config.Job {
	return config.Job{Name: "morning", Provider: "codex", Prompt: "仅输出：你好\n", TimeoutSeconds: 2}
}

func TestBuildCommand(t *testing.T) {
	job := testJob()
	job.Model, job.Effort, job.ExtraArgs = "custom", `high"\`, []string{"--flag", "value"}
	want := CommandSpec{
		Command: "/other/codex", HasStdin: true, Stdin: job.Prompt,
		Args: []string{"exec", "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only",
			"--color", "never", "-m", "custom", "-c", `model_reasoning_effort="high\"\\"`, "--flag", "value", "-"},
	}
	if got, err := BuildCommand(job, executable(want.Command)); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("codex command = %+v, %v, want %+v", got, err, want)
	}

	job.Provider, job.Effort, job.TimeoutSeconds = "agy", "low", 42
	want = CommandSpec{Command: "agy", Args: []string{"-p", job.Prompt, "--disable-slash-commands",
		"--print-timeout", "42s", "--model", "custom", "--effort", "low", "--flag", "value"}}
	if got, err := BuildCommand(job, executable("")); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("agy command = %+v, %v, want %+v", got, err, want)
	}
	job.Provider = "unknown"
	if _, err := BuildCommand(job, executable("")); err == nil {
		t.Fatal("accepted an unknown provider")
	}
}

func TestRunCapturesStdinOutputAndJSON(t *testing.T) {
	var log bytes.Buffer
	path := script(t, "cat\nprintf '%s' 'a diagnostic' >&2\n")
	result := Run(context.Background(), testJob(), Options{LookupEnv: executable(path), Logger: &log})
	if !result.OK || result.Status != "success" || result.Stdout != testJob().Prompt ||
		result.Stderr != "a diagnostic" || result.Code == nil || *result.Code != 0 {
		t.Fatalf("unexpected result: %+v", result)
	}
	var logged Result
	if err := json.Unmarshal(log.Bytes(), &logged); err != nil || !reflect.DeepEqual(logged, result) ||
		bytes.Count(log.Bytes(), []byte("\n")) != 1 || logged.Timestamp.IsZero() {
		t.Fatalf("unexpected JSON log: %q (%v)", log.String(), err)
	}
}

func TestRunBoundsBothStreamsAndReportsExit(t *testing.T) {
	job := testJob()
	job.Provider = "agy"
	path := script(t, "if read -r input; then exit 99; fi\n"+
		"printf '%s' '"+strings.Repeat("x", 6000)+"'\n"+
		"printf '%s' '"+strings.Repeat("y", 6000)+"' >&2\nexit 17\n")
	result := Run(context.Background(), job, Options{LookupEnv: executable(path), Logger: io.Discard})
	if result.OK || result.Status != "failed" || result.TimedOut || result.Code == nil || *result.Code != 17 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.Stdout != strings.Repeat("x", 4096)+"\n[truncated]" ||
		result.Stderr != strings.Repeat("y", 4096)+"\n[truncated]" {
		t.Errorf("outputs were not truncated: stdout %d, stderr %d", len(result.Stdout), len(result.Stderr))
	}
}

func TestRunDryRunAndStartError(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	opts := Options{LookupEnv: executable(missing), Logger: io.Discard, DryRun: true}
	if result := Run(context.Background(), testJob(), opts); !result.OK || result.Status != "dry-run" || result.Code != nil {
		t.Errorf("dry-run result: %+v", result)
	}
	opts.DryRun = false
	if result := Run(context.Background(), testJob(), opts); result.OK || result.Code != nil || !strings.Contains(result.Stderr, missing) {
		t.Errorf("start error result: %+v", result)
	}
}

func TestRunTimeoutSendsTERM(t *testing.T) {
	job := testJob()
	job.TimeoutSeconds = 1
	path := script(t, "trap 'echo received-term; exit 0' TERM\nwhile :; do :; done\n")
	result := Run(context.Background(), job, Options{LookupEnv: executable(path), Logger: io.Discard, KillGrace: time.Second})
	if result.OK || result.Status != "timeout" || !result.TimedOut || result.Code == nil || *result.Code != 0 || result.Stdout != "received-term\n" {
		t.Fatalf("timeout result: %+v", result)
	}
}

func TestRunCancellationEscalatesToKILL(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	job := testJob()
	job.TimeoutSeconds = 10
	ready := filepath.Join(t.TempDir(), "ready")
	path := script(t, "trap '' TERM\n: > "+shellQuote(ready)+"\nwhile :; do :; done\n")
	done := make(chan Result, 1)
	go func() {
		done <- Run(ctx, job, Options{LookupEnv: executable(path), Logger: io.Discard, KillGrace: 50 * time.Millisecond})
	}()
	deadline := time.After(3 * time.Second)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case <-ticker.C:
		case <-deadline:
			t.Fatal("helper did not install its signal handler")
		}
	}
	cancel()
	select {
	case result := <-done:
		if result.OK || result.Status != "aborted" || result.TimedOut || result.Code != nil {
			t.Errorf("canceled run: %+v", result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("helper was not killed after the grace period")
	}
}

func TestRunHandlesInjectedPanics(t *testing.T) {
	result := Run(context.Background(), testJob(), Options{
		LookupEnv: func(string) string { panic("lookup failed") },
		Logger:    panicWriter{},
	})
	if result.OK || !strings.Contains(result.Stderr, "lookup failed") {
		t.Errorf("injected failure: %+v", result)
	}
}

type panicWriter struct{}

func (panicWriter) Write([]byte) (int, error) {
	panic("logger failed")
}

func executable(path string) func(string) string {
	return func(string) string { return path }
}

func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-cli")
	if err := os.WriteFile(path, []byte(fmt.Sprintf("#!/bin/sh\n%s", body)), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
