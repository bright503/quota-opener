package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/bright503/quota-opener/internal/config"
	"github.com/bright503/quota-opener/internal/runner"
	"github.com/bright503/quota-opener/internal/scheduler"
)

const help = `Usage: quota-opener [options]

  -c, --config <path>   Load this JSON file (default: CONFIG_PATH or /config/config.json)
  --validate-config    Validate the configuration and print a summary
  --dry-run            Log matching jobs without launching either provider
  --run-now            Run all enabled jobs in configuration order
  --run-job <name>     Run a named job, even if disabled
  -h, --help           Show this help

Without an execution option, start the scheduler.`

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags, err := parseArgs(args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if flags.help {
		fmt.Fprintln(stdout, help)
		return 0
	}

	if (flags.validate && (flags.runNow || flags.named)) || (flags.runNow && flags.named) {
		fmt.Fprintln(stderr, "Choose only one of --validate-config, --run-now, or --run-job")
		return 1
	}

	cfg, err := config.Load(flags.path, nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	opts := runner.Options{DryRun: flags.dryRun, Logger: stdout}
	switch {
	case flags.validate:
		fmt.Fprintln(stdout, "Configuration is valid.")
		printSummary(stdout, cfg)
	case flags.named:
		for _, job := range cfg.Jobs {
			if job.Name == flags.jobName {
				if runner.Run(ctx, job, opts).OK {
					return 0
				}
				return 1
			}
		}
		fmt.Fprintf(stderr, "Unknown job %q\n", flags.jobName)
		return 1
	case flags.runNow:
		code := 0
		for _, job := range cfg.Jobs {
			if job.Enabled && !runner.Run(ctx, job, opts).OK {
				code = 1
			}
		}
		return code
	default:
		runScheduler(ctx, cfg, flags.dryRun, stdout, stderr)
	}
	return 0
}

type cliOptions struct {
	path, jobName                         string
	help, dryRun, validate, runNow, named bool
}

func parseArgs(args []string) (cliOptions, error) {
	var opts cliOptions
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "--" && len(args) == 0 {
			break
		}
		name, value, attached := strings.Cut(arg, "=")
		if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") {
			// Short flags can be grouped, and -c consumes the rest of the group.
			short := strings.TrimLeft(arg[1:], "h")
			opts.help = opts.help || len(short) < len(arg)-1
			switch {
			case strings.HasPrefix(short, "c"):
				name, value, attached = "-c", short[1:], len(short) > 1
			case short == "" && arg != "-":
				continue
			}
		}
		switch name {
		case "--config", "-c", "--run-job":
			if !attached {
				if len(args) == 0 || (strings.HasPrefix(args[0], "-") && args[0] != "-") {
					return opts, fmt.Errorf("option %s requires an argument", name)
				}
				value, args = args[0], args[1:]
			}
			if name == "--run-job" {
				opts.jobName, opts.named = value, true
			} else {
				opts.path = value
			}
		case "--help", "--dry-run", "--validate-config", "--run-now":
			if attached {
				return opts, fmt.Errorf("option %s does not take an argument", name)
			}
			switch name {
			case "--help":
				opts.help = true
			case "--dry-run":
				opts.dryRun = true
			case "--validate-config":
				opts.validate = true
			case "--run-now":
				opts.runNow = true
			}
		default:
			return opts, fmt.Errorf("unexpected argument %q", arg)
		}
	}
	return opts, nil
}

func printSummary(w io.Writer, cfg *config.Config) {
	fmt.Fprintf(w, "Timezone: %s\n", cfg.Timezone)
	if cfg.MaxConcurrency > 0 {
		fmt.Fprintf(w, "Max concurrency: %d\n", cfg.MaxConcurrency)
	} else {
		fmt.Fprintln(w, "Max concurrency: unlimited")
	}
	for _, job := range cfg.Jobs {
		state := "enabled"
		if !job.Enabled {
			state = "disabled"
		}
		fmt.Fprintf(w, "  %q [%s, %s] %s (%s)\n", job.Name, job.Provider, state, job.Cron, job.Timezone)
	}
}

func runScheduler(ctx context.Context, cfg *config.Config, dryRun bool, stdout, stderr io.Writer) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := scheduler.New(cfg, scheduler.Options{DryRun: dryRun, Logger: stdout, WarningLogger: stderr})
	printSummary(stdout, cfg)
	s.Start(ctx)
	var sig os.Signal
	select {
	case sig = <-signals:
	case <-ctx.Done():
	}
	cancel()
	s.Stop()
	if sig != nil {
		name := "SIGINT"
		if sig == syscall.SIGTERM {
			name = "SIGTERM"
		}
		fmt.Fprintf(stdout, "Received %s. Stopping the scheduler.\n", name)
	}
}
