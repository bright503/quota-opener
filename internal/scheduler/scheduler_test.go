package scheduler

import (
	"bytes"
	"context"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bright503/quota-opener/internal/config"
	"github.com/bright503/quota-opener/internal/cron"
	"github.com/bright503/quota-opener/internal/runner"
)

func TestTickMatchesZonesAndDeduplicates(t *testing.T) {
	jobs := []config.Job{
		job(t, "shanghai", "30 6 * * 1-5", "Asia/Shanghai"),
		job(t, "utc", "30 6 * * 1-5", "UTC"),
		job(t, "disabled", "30 22 * * 0", "UTC"),
	}
	jobs[2].Enabled = false
	var runs []string
	s := New(&config.Config{Jobs: jobs}, Options{
		RunJob: func(_ context.Context, job config.Job, _ runner.Options) runner.Result {
			runs = append(runs, job.Name)
			return runner.Result{}
		},
	})
	for _, at := range []string{"2026-12-06T22:29:59Z", "2026-12-06T22:30:00Z", "2026-12-06T22:30:59Z", "2026-12-07T06:30:00Z"} {
		s.Tick(context.Background(), instant(t, at))
		s.active.Wait()
	}
	if want := []string{"shanghai", "utc"}; !reflect.DeepEqual(runs, want) {
		t.Errorf("ran %v, want %v", runs, want)
	}
}

func TestTickDeduplicatesRepeatedDSTMinutes(t *testing.T) {
	var runs int
	s := New(&config.Config{Jobs: []config.Job{job(t, "fall-back", "30,31 1 * * *", "America/New_York")}}, Options{
		RunJob: func(context.Context, config.Job, runner.Options) runner.Result {
			runs++
			return runner.Result{}
		},
	})
	for _, at := range []string{"05:30", "05:31", "06:30", "06:31"} {
		s.Tick(context.Background(), instant(t, "2026-11-01T"+at+":00Z"))
		s.active.Wait()
	}
	if runs != 2 {
		t.Errorf("ran %d jobs across the DST change", runs)
	}
	s.Tick(context.Background(), instant(t, "2026-11-02T06:30:00Z"))
	s.active.Wait()
	if runs != 3 {
		t.Errorf("ran %d jobs after the next day", runs)
	}
}

func TestTickKeepsOnlyCurrentAndPreviousDates(t *testing.T) {
	var runs int
	s := New(&config.Config{Jobs: []config.Job{job(t, "midnight", "0,59 * * * *", "Asia/Shanghai")}}, Options{
		RunJob: func(context.Context, config.Job, runner.Options) runner.Result {
			runs++
			return runner.Result{}
		},
	})
	for _, at := range []string{"2026-12-06T15:59:00Z", "2026-12-06T16:00:00Z", "2026-12-06T15:59:30Z"} {
		s.Tick(context.Background(), instant(t, at))
		s.active.Wait()
	}
	if runs != 2 {
		t.Errorf("ran %d jobs around midnight", runs)
	}
	// An unmatched tick days later still expires old records.
	s.Tick(context.Background(), instant(t, "2026-12-10T16:01:00Z"))
	for day, minutes := range s.seen["midnight"].days {
		if day.Day() != 11 || len(minutes) != 0 {
			t.Errorf("retained old minutes on %v: %v", day, minutes)
		}
	}
}

func TestTickSkipsOverlapOncePerMinute(t *testing.T) {
	ctx := context.Background()
	var logs bytes.Buffer
	started := make(chan string, 5)
	release := make(chan struct{})
	s := New(&config.Config{Jobs: []config.Job{
		job(t, "slow", "* * * * *", "UTC"),
		job(t, "fast", "31 * * * *", "UTC"),
	}}, Options{
		Logger: &logs,
		RunJob: func(_ context.Context, job config.Job, _ runner.Options) runner.Result {
			started <- job.Name
			if job.Name == "slow" {
				<-release
			}
			return runner.Result{}
		},
	})
	t.Cleanup(s.Stop)
	defer close(release)
	at := instant(t, "2026-12-07T06:30:00Z")
	s.Tick(ctx, at)
	if got := receive(t, started); got != "slow" {
		t.Fatalf("first run: %s", got)
	}
	s.Tick(ctx, at.Add(time.Minute))
	s.Tick(ctx, at.Add(time.Minute+time.Second))
	if got := receive(t, started); got != "fast" {
		t.Fatalf("second run: %s", got)
	}
	if got := logs.String(); strings.Count(got, "previous run is still active") != 1 || !strings.Contains(got, `Skipping "slow"`) {
		t.Errorf("unexpected overlap warning: %s", got)
	}
}

func TestStartPollsImmediatelyAndStopWaits(t *testing.T) {
	ctx := context.Background()
	started := make(chan config.Job, 2)
	release := make(chan struct{})
	stopDone := make(chan struct{})
	now := instant(t, "2026-12-07T06:30:00Z")
	calls := 0
	s := New(&config.Config{Jobs: []config.Job{job(t, "poll", "31 * * * *", "UTC")}}, Options{
		TickInterval: 10 * time.Millisecond, DryRun: true, Logger: io.Discard,
		Now: func() time.Time {
			at := now.Add(time.Duration(calls) * time.Minute)
			calls++
			return at
		},
		RunJob: func(_ context.Context, job config.Job, opts runner.Options) runner.Result {
			if !opts.DryRun {
				t.Error("dry run option was not forwarded")
			}
			started <- job
			<-release
			return runner.Result{}
		},
	})
	s.Start(ctx)
	s.Start(ctx)
	receive(t, started)
	go func() { s.Stop(); close(stopDone) }()
	select {
	case <-stopDone:
		close(release)
		t.Fatal("Stop returned during a run")
	case <-time.After(25 * time.Millisecond):
	}
	close(release)
	receive(t, stopDone)
	if calls < 2 {
		t.Errorf("wanted an initial poll and an interval poll, got %d", calls)
	}
	s.Tick(ctx, now.Add(61*time.Minute))
	s.Stop()
	if len(started) != 0 {
		t.Error("launched a task after Stop")
	}
}

func TestRunnerPanicClearsRunningState(t *testing.T) {
	var logs bytes.Buffer
	s := New(&config.Config{Jobs: []config.Job{job(t, "retry", "* * * * *", "UTC")}}, Options{
		Logger: &logs,
		RunJob: func(context.Context, config.Job, runner.Options) runner.Result {
			panic("injected failure")
		},
	})
	at := instant(t, "2026-12-07T06:30:00Z")
	s.Tick(context.Background(), at)
	s.active.Wait()
	s.Tick(context.Background(), at.Add(time.Minute))
	s.Stop()
	if got := strings.Count(logs.String(), `"retry": injected failure`); got != 2 {
		t.Errorf("wanted two runs, got %d in %q", got, logs.String())
	}
}

func job(t *testing.T, name, expr, zone string) config.Job {
	t.Helper()
	s, err := cron.Parse(expr)
	if err != nil {
		t.Fatal(err)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	return config.Job{Name: name, Enabled: true, Cron: expr, ParsedCron: s, Timezone: zone, Location: loc}
}

func instant(t *testing.T, text string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case got := <-ch:
		return got
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for scheduler")
		var zero T
		return zero
	}
}
