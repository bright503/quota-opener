package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bright503/quota-opener/internal/cron"
)

const exampleJob = `{"name":"morning","provider":"codex","cron":"30 6 * * 1-5"}`

func TestLoadDefaultsAndPathPriority(t *testing.T) {
	path := writeConfig(t, `{"jobs":[`+exampleJob+`]}`)
	envPath := writeConfig(t, `{"timezone":"Europe/Paris","jobs":[`+exampleJob+`]}`)
	lookup := func(key string) string {
		return map[string]string{"CONFIG_PATH": envPath, "TZ": "UTC"}[key]
	}
	cfg, err := Load(path, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxConcurrency != 0 {
		t.Errorf("default MaxConcurrency = %d, want 0", cfg.MaxConcurrency)
	}
	job := cfg.Jobs[0]
	if cfg.Timezone != "UTC" || job.Timezone != "UTC" || job.Location != cfg.Location {
		t.Fatalf("unexpected timezones: %+v / %+v", cfg, job)
	}
	if !job.Enabled || job.Prompt != "仅输出：你好" || job.TimeoutSeconds != 120 || job.ExtraArgs == nil ||
		len(job.ExtraArgs) != 0 || job.Model != "" || job.Effort != "" {
		t.Errorf("unexpected job defaults: %+v", job)
	}
	if !job.ParsedCron.Matches(cron.DateParts{Minute: 30, Hour: 6, Day: 7, Month: 12, DayOfWeek: 1}) {
		t.Error("expected pre-parsed cron to match")
	}
	cfg, err = Load("", lookup)
	if err != nil || cfg.Timezone != "Europe/Paris" {
		t.Fatalf("environment config path: cfg = %+v, err = %v", cfg, err)
	}
	cfg, err = Load(path, func(string) string { return "" })
	if err != nil || cfg.Timezone != "Asia/Shanghai" {
		t.Fatalf("default timezone: cfg = %+v, err = %v", cfg, err)
	}
	_, err = Load("", func(string) string { return "" })
	if !strings.Contains(errorText(err), "/config/config.json") {
		t.Errorf("unexpected default path result: %v", err)
	}
}

func TestLoadMaxConcurrency(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int
	}{
		{`1`, 1}, {`2`, 2}, {`2.0`, 2},
		{`null`, 0}, {`0`, 0}, {`-1`, 0}, {`1.5`, 0},
		{`"1"`, 0}, {`true`, 0}, {`9007199254740992`, 0},
	} {
		t.Run(tc.value, func(t *testing.T) {
			path := writeConfig(t, `{"maxConcurrency":`+tc.value+`,"jobs":[`+exampleJob+`]}`)
			cfg, err := Load(path, func(string) string { return "UTC" })
			if tc.want == 0 {
				if !strings.Contains(errorText(err), "maxConcurrency must be a positive integer") {
					t.Fatalf("expected positive integer error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.MaxConcurrency != tc.want {
				t.Errorf("MaxConcurrency = %d, want %d", cfg.MaxConcurrency, tc.want)
			}
		})
	}
}

func TestLoadOverrides(t *testing.T) {
	efforts := []string{"low", "medium", "high", "xhigh", "max"}
	jobs := []string{`{"name":"custom","provider":"codex","cron":"* * * * *","enabled":false,
		"timezone":"Pacific/Auckland","prompt":"  custom prompt  ","model":"custom","effort":"custom effort",
		"timeoutSeconds":9.0,"extraArgs":["--flag","value",""]}`}
	for _, effort := range efforts {
		jobs = append(jobs, `{"name":"`+effort+`","provider":"agy","effort":"`+effort+`","cron":"* * * * *","timeoutSeconds":1e2}`)
	}
	path := writeConfig(t, `{"timezone":"Europe/Paris","jobs":[`+strings.Join(jobs, ",")+`]}`)
	cfg, err := Load(path, func(string) string { return "UTC" })
	if err != nil {
		t.Fatal(err)
	}
	job := cfg.Jobs[0]
	if job.Enabled || job.Location.String() != "Pacific/Auckland" || job.Prompt != "  custom prompt  " ||
		job.Model != "custom" || job.Effort != "custom effort" || job.TimeoutSeconds != 9 ||
		!reflect.DeepEqual(job.ExtraArgs, []string{"--flag", "value", ""}) {
		t.Errorf("overrides: %+v", job)
	}
	for i, job := range cfg.Jobs[1:] {
		if job.Timezone != "Europe/Paris" || job.Effort != efforts[i] || job.TimeoutSeconds != 100 {
			t.Errorf("agy job: %+v", job)
		}
	}
}

func TestLoadRejectsInvalidConfig(t *testing.T) {
	for _, tc := range []struct{ data, want string }{
		{"{broken", "invalid JSON"}, {exampleJob + exampleJob, "invalid JSON"},
		{"null", "config must be an object"}, {"[]", "config must be an object"},
		{`{}`, "jobs must be a non-empty array"}, {`{"jobs":null}`, "jobs must be a non-empty array"},
		{`{"jobs":[]}`, "jobs must be a non-empty array"}, {`{"jobs":{}}`, "jobs must be a non-empty array"},
		{`{"jobs":[null]}`, "jobs[0]: must be an object"},
		{`{"jobs":[` + exampleJob + "," + exampleJob + "]}", `jobs[1]: duplicate job name "morning"`},
	} {
		_, err := Load(writeConfig(t, tc.data), func(string) string { return "" })
		if !strings.Contains(errorText(err), tc.want) {
			t.Errorf("load %s: %v, want %q", tc.data, err, tc.want)
		}
	}
	for _, zone := range []string{`null`, `""`, `" "`, `true`, `"+08:00"`, `"Local"`, `"Mars/Olympus"`} {
		_, err := Load(writeConfig(t, `{"timezone":`+zone+`,"jobs":[`+exampleJob+`]}`), nil)
		if !strings.Contains(errorText(err), "timezone must be a valid IANA time zone") {
			t.Errorf("timezone %s: %v", zone, err)
		}
	}
	path := writeConfig(t, `{"jobs":[`+exampleJob+`]}`)
	if _, err := Load(path, func(string) string { return "Mars/Olympus" }); err == nil {
		t.Error("accepted invalid TZ")
	}
	missing := filepath.Join(t.TempDir(), "missing.json")
	if _, err := Load(missing, nil); !strings.Contains(errorText(err), "cannot read config "+missing) {
		t.Errorf("missing config: %v", err)
	}
}

func TestLoadRejectsInvalidJobFields(t *testing.T) {
	for _, tc := range []struct{ field, value, provider string }{
		{"name", `" "`, ""}, {"name", `1`, ""}, {"enabled", `"false"`, ""}, {"enabled", `null`, ""},
		{"provider", `"other"`, ""}, {"cron", "", ""}, {"cron", `"99 * * * *"`, ""},
		{"timezone", `"Not/A_Zone"`, ""}, {"timezone", `null`, ""},
		{"prompt", `""`, ""}, {"model", `1`, ""}, {"model", `""`, ""}, {"model", `" "`, ""}, {"model", `null`, ""},
		{"effort", `""`, ""}, {"effort", `"custom"`, "agy"}, {"effort", `null`, ""},
		{"timeoutSeconds", `0`, ""}, {"timeoutSeconds", `2.5`, ""}, {"timeoutSeconds", `9007199254740992`, ""},
		{"extraArgs", `"--flag"`, ""}, {"extraArgs", `["--flag",null]`, ""}, {"extraArgs", `null`, ""},
	} {
		var job map[string]json.RawMessage
		if err := json.Unmarshal([]byte(exampleJob), &job); err != nil {
			t.Fatal(err)
		}
		if tc.provider != "" {
			job["provider"] = json.RawMessage(`"` + tc.provider + `"`)
		}
		if tc.value == "" {
			delete(job, tc.field)
		} else {
			job[tc.field] = json.RawMessage(tc.value)
		}
		data, err := json.Marshal(job)
		if err != nil {
			t.Fatal(err)
		}
		_, err = Load(writeConfig(t, `{"timezone":"UTC","jobs":[`+string(data)+`]}`), nil)
		if !strings.Contains(errorText(err), "jobs[0]: "+tc.field) {
			t.Errorf("%s %s: %v", tc.field, tc.value, err)
		}
	}
}

func writeConfig(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
