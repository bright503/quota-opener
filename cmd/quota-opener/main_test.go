package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bright503/quota-opener/internal/runner"
)

func TestHelpAndArgumentErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
		text string
	}{
		{[]string{"--help"}, 0, "Usage: quota-opener"},
		{[]string{"-h"}, 0, "Usage: quota-opener"},
		{[]string{"-hh"}, 0, "Usage: quota-opener"},
		{[]string{"--validate-config", "--run-now"}, 1, "Choose only one"},
		{[]string{"--validate-config", "--run-job", "first"}, 1, "Choose only one"},
		{[]string{"--run-now", "--run-job="}, 1, "Choose only one"},
		{[]string{"--run-job"}, 1, "requires an argument"},
		{[]string{"--config", "--dry-run"}, 1, "requires an argument"},
		{[]string{"--dry-run=true"}, 1, "does not take an argument"},
		{[]string{"--unknown"}, 1, "unexpected argument"},
		{[]string{"extra"}, 1, "unexpected argument"},
	} {
		code, stdout, stderr := runCLI(tc.args...)
		if code != tc.code || !strings.Contains(stdout+stderr, tc.text) {
			t.Errorf("%v = %d, %q, %q", tc.args, code, stdout, stderr)
		}
	}
}

func TestValidateConfigCLI(t *testing.T) {
	path := testConfig(t)
	for _, args := range [][]string{
		{"--config", path, "--validate-config"},
		{"-c", path, "--validate-config"},
		{"--config=" + path, "--validate-config"},
		{"-c" + path, "--validate-config"},
	} {
		code, stdout, stderr := runCLI(args...)
		if code != 0 || !strings.Contains(stdout, "Configuration is valid.") ||
			!strings.Contains(stdout, "Max concurrency: unlimited\n") || !strings.Contains(stdout, `"disabled" [agy, disabled]`) || stderr != "" {
			t.Errorf("%v = %d, %q, %q", args, code, stdout, stderr)
		}
	}
	if code, _, stderr := runCLI("--validate-config", "-c", path+".missing"); code != 1 || !strings.Contains(stderr, "cannot read config") {
		t.Errorf("validation of missing config: %d, %q", code, stderr)
	}
}

func TestValidateConfigCLIMaxConcurrency(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{"timezone":"UTC","maxConcurrency":2,"jobs":[{"name":"test","provider":"codex","cron":"* * * * *"}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runCLI("--validate-config", "--config", path)
	if code != 0 || !strings.Contains(stdout, "Max concurrency: 2\n") || stderr != "" {
		t.Errorf("validation with maxConcurrency: %d, %q, %q", code, stdout, stderr)
	}
}

func TestManualModes(t *testing.T) {
	path := testConfig(t)
	t.Setenv("CONFIG_PATH", path)
	failed := filepath.Join(t.TempDir(), "missing-cli")
	passed := filepath.Join(t.TempDir(), "fake-cli")
	if err := os.WriteFile(passed, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_BIN", failed)
	t.Setenv("AGY_BIN", passed)

	code, stdout, stderr := runCLI("--run-now", "--dry-run")
	logs := readLogs(t, stdout)
	if code != 0 || stderr != "" || len(logs) != 2 || logs[0].Job != "first" || logs[1].Job != "last" ||
		logs[0].Status != "dry-run" || logs[1].Status != "dry-run" {
		t.Errorf("run-now dry run: %d, %q, %q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI("--run-now")
	logs = readLogs(t, stdout)
	if code != 1 || stderr != "" || len(logs) != 2 || logs[0].OK || !logs[1].OK {
		t.Errorf("run-now with mixed results: %d, %q, %q", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI("--run-job", "disabled")
	logs = readLogs(t, stdout)
	if code != 0 || stderr != "" || len(logs) != 1 || logs[0].Job != "disabled" || !logs[0].OK {
		t.Errorf("run disabled job: %d, %q, %q", code, stdout, stderr)
	}

	if code, _, stderr := runCLI("--run-job=unknown"); code != 1 || !strings.Contains(stderr, `Unknown job "unknown"`) {
		t.Errorf("unknown job: %d, %q", code, stderr)
	}
}

func TestSchedulerSignals(t *testing.T) {
	for _, tc := range []struct {
		name string
		sig  os.Signal
	}{{"SIGINT", os.Interrupt}, {"SIGTERM", syscall.SIGTERM}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSchedulerChild$")
			cmd.Env = append(os.Environ(), "QUOTA_OPENER_TEST_CONFIG="+testConfig(t), "GORACE=atexit_sleep_ms=0")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			pipe, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var sent bool
			var lines []string
			scanner := bufio.NewScanner(pipe)
			for scanner.Scan() {
				line := scanner.Text()
				lines = append(lines, line)
				if !sent && strings.Contains(line, `"last" [agy, enabled]`) {
					if err := cmd.Process.Signal(tc.sig); err != nil {
						t.Error(err)
						break
					}
					sent = true
				}
			}
			if err := cmd.Wait(); err != nil {
				t.Fatalf("scheduler exit: %v, stdout %q, stderr %q", err, lines, stderr.String())
			}
			if !sent || !strings.Contains(strings.Join(lines, "\n"), "Received "+tc.name+". Stopping the scheduler.") {
				t.Errorf("unexpected scheduler output: %q", lines)
			}
		})
	}
}

func TestSchedulerChild(t *testing.T) {
	if path := os.Getenv("QUOTA_OPENER_TEST_CONFIG"); path != "" {
		os.Exit(run(context.Background(), []string{"--config", path, "--dry-run"}, os.Stdout, os.Stderr))
	}
}

func testConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{"timezone":"UTC","jobs":[
		{"name":"first","provider":"codex","cron":"0 0 31 2 *"},
		{"name":"disabled","provider":"agy","cron":"0 0 31 2 *","enabled":false},
		{"name":"last","provider":"agy","cron":"0 0 31 2 *"}
	]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func runCLI(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func readLogs(t *testing.T, stdout string) []runner.Result {
	t.Helper()
	var logs []runner.Result
	scanner := bufio.NewScanner(strings.NewReader(stdout))
	for scanner.Scan() {
		var result runner.Result
		if err := json.Unmarshal(scanner.Bytes(), &result); err != nil {
			t.Fatalf("invalid JSON log %q: %v", scanner.Text(), err)
		}
		logs = append(logs, result)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return logs
}
