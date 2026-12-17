package scheduler

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/bright503/quota-opener/internal/config"
	"github.com/bright503/quota-opener/internal/cron"
	"github.com/bright503/quota-opener/internal/runner"
)

type Options struct {
	TickInterval  time.Duration
	Now           func() time.Time
	RunJob        func(context.Context, config.Job, runner.Options) runner.Result
	DryRun        bool
	LookupEnv     func(string) string
	Logger        io.Writer
	WarningLogger io.Writer
}

type Scheduler struct {
	cfg    *config.Config
	opts   Options
	runner runner.Options

	mu           sync.Mutex
	polling      *poller
	stopped      bool
	draining     chan struct{}
	running      map[string]struct{} // Includes queued jobs to prevent overlap.
	queue        []queuedJob
	runningCount int
	seen         map[string]*seenMinutes
	active       sync.WaitGroup
}

type queuedJob struct {
	ctx context.Context
	job config.Job
}

type poller struct {
	stop chan struct{}
	done chan struct{}
}

type seenMinutes struct {
	latest time.Time
	days   map[time.Time]map[string]struct{}
}

func New(cfg *config.Config, opts Options) *Scheduler {
	if opts.TickInterval <= 0 {
		opts.TickInterval = time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.RunJob == nil {
		opts.RunJob = runner.Run
	}
	if opts.WarningLogger == nil {
		opts.WarningLogger = opts.Logger
		if opts.WarningLogger == nil {
			opts.WarningLogger = os.Stderr
		}
	}
	if opts.Logger == nil {
		opts.Logger = os.Stdout
	}
	var logMu sync.Mutex
	opts.WarningLogger = lockedWriter{&logMu, opts.WarningLogger}
	return &Scheduler{
		cfg: cfg, opts: opts,
		runner:  runner.Options{DryRun: opts.DryRun, LookupEnv: opts.LookupEnv, Logger: lockedWriter{&logMu, opts.Logger}},
		running: make(map[string]struct{}),
		seen:    make(map[string]*seenMinutes),
	}
}

// Start polls immediately in the background, then polls on each interval.
func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.polling != nil || s.draining != nil || ctx.Err() != nil {
		return
	}

	p := &poller{stop: make(chan struct{}), done: make(chan struct{})}
	s.stopped = false
	s.polling = p
	go s.poll(ctx, p)
}

func (s *Scheduler) poll(ctx context.Context, p *poller) {
	defer func() {
		s.mu.Lock()
		s.polling = nil
		close(p.done)
		s.mu.Unlock()
	}()
	ticker := time.NewTicker(s.opts.TickInterval)
	defer ticker.Stop()
	s.Tick(ctx, s.opts.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.stop:
			return
		case <-ticker.C:
			s.Tick(ctx, s.opts.Now())
		}
	}
}

// Stop stops polling and waits for all active jobs. The contexts used to
// start those jobs determine whether they are canceled or allowed to finish.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if done := s.draining; done != nil {
		s.mu.Unlock()
		<-done
		return
	}
	s.stopped = true
	s.draining = make(chan struct{})
	p := s.polling
	if p != nil {
		close(p.stop)
	}
	s.mu.Unlock()

	if p != nil {
		<-p.done
	}
	s.active.Wait()

	s.mu.Lock()
	close(s.draining)
	s.draining = nil
	s.mu.Unlock()
}

// Tick starts matching jobs in the background. It is safe to call alongside
// the polling loop or before Start.
func (s *Scheduler) Tick(ctx context.Context, now time.Time) {
	s.mu.Lock()
	if s.stopped || ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	var warnings []string
	partsByLocation := make(map[*time.Location]cron.DateParts)
	for _, job := range s.cfg.Jobs {
		if !job.Enabled || job.ParsedCron == nil {
			continue
		}
		loc := job.Location
		if loc == nil {
			loc = s.cfg.Location
		}
		if loc == nil {
			loc = time.UTC
		}
		parts, ok := partsByLocation[loc]
		if !ok {
			parts = cron.ZonedParts(now, loc)
			partsByLocation[loc] = parts
		}
		minutes := s.minutes(job.Name, parts)
		if !job.ParsedCron.Matches(parts) {
			continue
		}
		if _, seen := minutes[parts.MinuteKey]; seen {
			continue
		}
		minutes[parts.MinuteKey] = struct{}{}
		if _, running := s.running[job.Name]; running {
			warnings = append(warnings, fmt.Sprintf("%s Skipping %q at %s: previous run is still active\n",
				now.UTC().Format(time.RFC3339Nano), job.Name, parts.MinuteKey))
			continue
		}
		s.running[job.Name] = struct{}{}
		s.active.Add(1)
		if s.cfg.MaxConcurrency > 0 && s.runningCount >= s.cfg.MaxConcurrency {
			s.queue = append(s.queue, queuedJob{ctx: ctx, job: job})
			continue
		}
		s.runningCount++
		go s.run(ctx, job)
	}
	s.mu.Unlock()
	for _, warning := range warnings {
		fmt.Fprint(s.opts.WarningLogger, warning)
	}
}

func (s *Scheduler) minutes(name string, parts cron.DateParts) map[string]struct{} {
	day := time.Date(parts.Year, time.Month(parts.Month), parts.Day, 0, 0, 0, 0, time.UTC)
	seen := s.seen[name]
	if seen == nil {
		seen = &seenMinutes{latest: day, days: make(map[time.Time]map[string]struct{})}
		s.seen[name] = seen
	}
	previous := seen.latest.AddDate(0, 0, -1)
	// Keep both dates if the clock moves back past midnight.
	if day.After(seen.latest) || day.Before(previous) {
		seen.latest = day
		previous = day.AddDate(0, 0, -1)
		for date := range seen.days {
			if date != day && date != previous {
				delete(seen.days, date)
			}
		}
	}
	if seen.days[day] == nil {
		seen.days[day] = make(map[string]struct{})
	}
	return seen.days[day]
}

func (s *Scheduler) run(ctx context.Context, job config.Job) {
	defer s.active.Done()
	defer func() {
		value := recover()
		s.mu.Lock()
		s.runningCount--
		delete(s.running, job.Name)
		for len(s.queue) > 0 && s.runningCount < s.cfg.MaxConcurrency {
			next := s.queue[0]
			s.queue[0] = queuedJob{}
			s.queue = s.queue[1:]
			if next.ctx.Err() != nil {
				delete(s.running, next.job.Name)
				s.active.Done()
				continue
			}
			s.runningCount++
			go s.run(next.ctx, next.job)
		}
		s.mu.Unlock()
		if value != nil {
			fmt.Fprintf(s.opts.WarningLogger, "%s %q: %v\n", time.Now().UTC().Format(time.RFC3339Nano), job.Name, value)
		}
	}()
	s.opts.RunJob(ctx, job, s.runner)
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}
