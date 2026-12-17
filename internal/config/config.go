package config

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/bright503/quota-opener/internal/cron"
)

type Config struct {
	Timezone       string
	Location       *time.Location
	MaxConcurrency int
	Jobs           []Job
}

type Job struct {
	Name           string
	Enabled        bool
	Provider       string
	Cron           string
	ParsedCron     *cron.Schedule
	Timezone       string
	Location       *time.Location
	Prompt         string
	Model          string
	Effort         string
	TimeoutSeconds int
	ExtraArgs      []string
}

func Load(configPath string, lookupEnv func(string) string) (*Config, error) {
	if lookupEnv == nil {
		lookupEnv = os.Getenv
	}
	if configPath == "" {
		configPath = lookupEnv("CONFIG_PATH")
	}
	if configPath == "" {
		configPath = "/config/config.json"
	}
	source, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("cannot read config %s: %w", configPath, err)
	}
	var raw json.RawMessage
	if err := json.Unmarshal(source, &raw); err != nil {
		return nil, fmt.Errorf("invalid JSON in config %s: %w", configPath, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, fmt.Errorf("config must be an object")
	}
	var jobs []json.RawMessage
	if err := json.Unmarshal(fields["jobs"], &jobs); err != nil || len(jobs) == 0 {
		return nil, fmt.Errorf("config jobs must be a non-empty array")
	}

	cfg := &Config{Jobs: make([]Job, 0, len(jobs))}
	if value, ok := fields["maxConcurrency"]; ok {
		var limit float64
		if json.Unmarshal(value, &limit) != nil || !isPositiveInteger(limit) {
			return nil, fmt.Errorf("maxConcurrency must be a positive integer")
		}
		cfg.MaxConcurrency = int(limit)
	}
	if zone, ok := fields["timezone"]; ok {
		if err := json.Unmarshal(zone, &cfg.Timezone); err != nil {
			return nil, fmt.Errorf("timezone must be a valid IANA time zone")
		}
	} else {
		cfg.Timezone = lookupEnv("TZ")
		if cfg.Timezone == "" {
			cfg.Timezone = "Asia/Shanghai"
		}
	}
	cfg.Location, err = loadLocation(cfg.Timezone)
	if err != nil {
		return nil, err
	}

	names := make(map[string]struct{}, len(jobs))
	for i, rawJob := range jobs {
		job, err := parseJob(rawJob, cfg)
		if err != nil {
			return nil, fmt.Errorf("jobs[%d]: %w", i, err)
		}
		if _, exists := names[job.Name]; exists {
			return nil, fmt.Errorf("jobs[%d]: duplicate job name %q", i, job.Name)
		}
		names[job.Name] = struct{}{}
		cfg.Jobs = append(cfg.Jobs, job)
	}
	return cfg, nil
}

func parseJob(raw json.RawMessage, cfg *Config) (Job, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return Job{}, fmt.Errorf("must be an object")
	}

	job := Job{
		Enabled: true, Timezone: cfg.Timezone, Location: cfg.Location,
		Prompt: "仅输出：你好",
	}
	var extraArgs []*string
	timeout := 120.0
	for _, field := range []struct {
		name, typeDescription string
		dest                  any
	}{
		{"name", "a non-empty string", &job.Name},
		{"enabled", "a boolean", &job.Enabled},
		{"provider", "codex or agy", &job.Provider},
		{"cron", "a string with 5 fields", &job.Cron},
		{"timezone", "a valid IANA time zone", &job.Timezone},
		{"prompt", "a non-empty string", &job.Prompt},
		{"model", "a non-empty string", &job.Model},
		{"effort", "a non-empty string", &job.Effort},
		{"timeoutSeconds", "a positive integer", &timeout},
		{"extraArgs", "an array of strings", &extraArgs},
	} {
		if value, ok := fields[field.name]; ok {
			if string(value) == "null" || json.Unmarshal(value, field.dest) != nil {
				return Job{}, fmt.Errorf("%s must be %s", field.name, field.typeDescription)
			}
		}
	}
	if strings.TrimSpace(job.Name) == "" {
		return Job{}, fmt.Errorf("name must be a non-empty string")
	}
	if job.Provider != "codex" && job.Provider != "agy" {
		return Job{}, fmt.Errorf("provider must be codex or agy")
	}
	if job.Cron == "" {
		return Job{}, fmt.Errorf("cron expression must be a string with 5 fields")
	}
	var err error
	job.ParsedCron, err = cron.Parse(job.Cron)
	if err != nil {
		return Job{}, fmt.Errorf("cron: %w", err)
	}
	if job.Timezone != cfg.Timezone {
		job.Location, err = loadLocation(job.Timezone)
		if err != nil {
			return Job{}, err
		}
	}
	if strings.TrimSpace(job.Prompt) == "" {
		return Job{}, fmt.Errorf("prompt must be a non-empty string")
	}
	if _, present := fields["model"]; present && strings.TrimSpace(job.Model) == "" {
		return Job{}, fmt.Errorf("model must be a non-empty string")
	}
	if _, present := fields["effort"]; present {
		if strings.TrimSpace(job.Effort) == "" {
			return Job{}, fmt.Errorf("effort must be a non-empty string")
		}
		if job.Provider == "agy" {
			switch job.Effort {
			case "low", "medium", "high", "xhigh", "max":
			default:
				return Job{}, fmt.Errorf("effort for agy must be one of low, medium, high, xhigh, max")
			}
		}
	}
	if !isPositiveInteger(timeout) {
		return Job{}, fmt.Errorf("timeoutSeconds must be a positive integer")
	}
	job.TimeoutSeconds = int(timeout)
	job.ExtraArgs = make([]string, 0, len(extraArgs))
	for _, arg := range extraArgs {
		if arg == nil {
			return Job{}, fmt.Errorf("extraArgs must be an array of strings")
		}
		job.ExtraArgs = append(job.ExtraArgs, *arg)
	}
	return job, nil
}

func isPositiveInteger(value float64) bool {
	// Match the integer range supported by the original JSON config loader.
	return value >= 1 && value <= 1<<53-1 && math.Trunc(value) == value && float64(int(value)) == value
}

func loadLocation(zone string) (*time.Location, error) {
	if strings.TrimSpace(zone) != "" && zone != "Local" && zone[0] != '+' && zone[0] != '-' {
		if loc, err := time.LoadLocation(zone); err == nil {
			return loc, nil
		}
	}
	return nil, fmt.Errorf("timezone must be a valid IANA time zone")
}
