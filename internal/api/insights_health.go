package api

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/heartbeat"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/orchestrator"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/version"
)

// Limits of the worker check.
const (
	pingTimeout         = 2 * time.Second
	maxJobsWithoutShown = 20
	maxQueueChecks      = 8
	scheduleDueWindow   = time.Hour
)

// GetSystemHealth reports the state of each part of the system and of the
// workers of the caller's namespace. A failed check makes a part unknown or
// down; it never fails the call.
func (s *InsightsServer) GetSystemHealth(ctx context.Context, _ *connect.Request[ajsv1.GetSystemHealthRequest]) (*connect.Response[ajsv1.GetSystemHealthResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()

	pg := s.checkPostgres(ctx)
	tmp, tempOK := s.checkTemporal(ctx)
	orch := s.checkOrchestrator(ctx, tempOK)
	loops := s.checkLoops(ctx, pg.State == ajsv1.HealthState_HEALTH_STATE_OK, now)
	workers := &ajsv1.WorkerHealth{State: ajsv1.HealthState_HEALTH_STATE_UNKNOWN}
	if tempOK {
		workers = s.checkWorkers(ctx, p.NamespaceID, now)
	}

	comps := []*ajsv1.ComponentHealth{
		{Component: "api", State: ajsv1.HealthState_HEALTH_STATE_OK, Detail: version.Version},
		pg, tmp, orch,
	}
	if s.authorizer != nil {
		comps = append(comps, s.checkOpenFGA(ctx))
	}
	comps = append(comps, loops...)
	return connect.NewResponse(&ajsv1.GetSystemHealthResponse{
		ApiVersion: version.Version,
		Components: comps,
		Workers:    workers,
		CheckedAt:  timestamppb.New(now),
	}), nil
}

func (s *InsightsServer) checkPostgres(ctx context.Context) *ajsv1.ComponentHealth {
	c := &ajsv1.ComponentHealth{Component: "postgres"}
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	start := time.Now()
	if err := s.pool.Ping(ctx); err != nil {
		s.logger.WarnContext(ctx, "health: postgres ping failed", "error", err)
		c.State, c.Detail = ajsv1.HealthState_HEALTH_STATE_DOWN, "unreachable"
		return c
	}
	c.State, c.Latency = ajsv1.HealthState_HEALTH_STATE_OK, durationpb.New(time.Since(start))
	return c
}

func (s *InsightsServer) checkOpenFGA(ctx context.Context) *ajsv1.ComponentHealth {
	c := &ajsv1.ComponentHealth{Component: "openfga"}
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	start := time.Now()
	if err := s.authorizer.Ping(ctx); err != nil {
		s.logger.WarnContext(ctx, "health: openfga ping failed", "error", err)
		c.State, c.Detail = ajsv1.HealthState_HEALTH_STATE_DOWN, "unreachable"
		return c
	}
	c.State, c.Latency = ajsv1.HealthState_HEALTH_STATE_OK, durationpb.New(time.Since(start))
	return c
}

// checkTemporal also reports whether Temporal answered.
func (s *InsightsServer) checkTemporal(ctx context.Context) (*ajsv1.ComponentHealth, bool) {
	c := &ajsv1.ComponentHealth{Component: "temporal"}
	if s.temporal == nil {
		c.State, c.Detail = ajsv1.HealthState_HEALTH_STATE_UNKNOWN, "not configured"
		return c, false
	}
	start := time.Now()
	if err := s.temporal.Check(ctx); err != nil {
		s.logger.WarnContext(ctx, "health: temporal check failed", "error", err)
		c.State, c.Detail = ajsv1.HealthState_HEALTH_STATE_DOWN, "unreachable"
		return c, false
	}
	c.State, c.Latency = ajsv1.HealthState_HEALTH_STATE_OK, durationpb.New(time.Since(start))
	return c, true
}

func (s *InsightsServer) checkOrchestrator(ctx context.Context, temporalOK bool) *ajsv1.ComponentHealth {
	c := &ajsv1.ComponentHealth{Component: "orchestrator", State: ajsv1.HealthState_HEALTH_STATE_UNKNOWN}
	if !temporalOK {
		return c
	}
	n, err := s.temporal.Pollers(ctx, s.orchestratorQueue, WorkflowPollers)
	switch {
	case err != nil:
		s.logger.WarnContext(ctx, "health: orchestrator pollers", "error", err)
	case n == 0:
		c.State, c.Detail = ajsv1.HealthState_HEALTH_STATE_DOWN, "no orchestrator polling"
	default:
		c.State, c.Detail = ajsv1.HealthState_HEALTH_STATE_OK, fmt.Sprintf("%d pollers", n)
	}
	return c
}

// checkLoops reports the run reconciler, the schedule reconciler and the
// Slack sender, from their heartbeats.
func (s *InsightsServer) checkLoops(ctx context.Context, pgOK bool, now time.Time) []*ajsv1.ComponentHealth {
	names := []string{heartbeat.RunReconciler, heartbeat.ScheduleReconciler, heartbeat.SlackSender}
	out := make([]*ajsv1.ComponentHealth, len(names))
	beats := map[string]time.Time{}
	intervals := map[string]time.Duration{}
	if pgOK {
		rows, err := s.q.ListComponentHeartbeats(ctx)
		if err != nil {
			s.logger.WarnContext(ctx, "health: list heartbeats", "error", err)
			pgOK = false
		}
		for _, r := range rows {
			beats[r.Component] = r.LastOkAt
			intervals[r.Component] = time.Duration(r.IntervalMs) * time.Millisecond
		}
	}
	for i, name := range names {
		c := &ajsv1.ComponentHealth{Component: name, State: ajsv1.HealthState_HEALTH_STATE_UNKNOWN}
		out[i] = c
		last, seen := beats[name]
		switch {
		case name == heartbeat.SlackSender && s.secretKey == nil:
			c.State, c.Detail = ajsv1.HealthState_HEALTH_STATE_OFF, "AJS_SECRET_KEY not set"
		case !pgOK:
		case !seen:
			c.Detail = "no pass yet"
		default:
			c.State = healthStateOf(heartbeat.StateOf(last, intervals[name], now))
			c.Detail = "last pass " + ago(now.Sub(last)) + " ago"
			c.LastOkAt = timestamppb.New(last)
		}
	}
	return out
}

func healthStateOf(s heartbeat.State) ajsv1.HealthState {
	switch s {
	case heartbeat.OK:
		return ajsv1.HealthState_HEALTH_STATE_OK
	case heartbeat.Degraded:
		return ajsv1.HealthState_HEALTH_STATE_DEGRADED
	default:
		return ajsv1.HealthState_HEALTH_STATE_DOWN
	}
}

// ago formats an age as "45s", "4m" or "3h".
func ago(d time.Duration) string {
	d = max(d, 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
}

// checkWorkers counts the jobs that need a worker now and those that have
// one. Temporal is known to answer.
func (s *InsightsServer) checkWorkers(ctx context.Context, nsID uuid.UUID, now time.Time) *ajsv1.WorkerHealth {
	unknown := &ajsv1.WorkerHealth{State: ajsv1.HealthState_HEALTH_STATE_UNKNOWN}
	active, err := s.activeJobs(ctx, nsID, now)
	if err != nil {
		s.logger.WarnContext(ctx, "health: active jobs", "error", err)
		return unknown
	}
	if len(active) == 0 {
		return &ajsv1.WorkerHealth{State: ajsv1.HealthState_HEALTH_STATE_OK}
	}

	queues := make(map[string]string, len(active)) // job -> queue
	for _, job := range active {
		queues[job] = s.taskQueueOverride
		if queues[job] == "" {
			queues[job] = orchestrator.TaskQueueFor(nsID.String(), job)
		}
	}
	counts := map[string]int{} // queue -> activity pollers
	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		failed bool
		sem    = make(chan struct{}, maxQueueChecks)
	)
	for _, q := range distinct(queues) {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			n, err := s.temporal.Pollers(ctx, q, ActivityPollers)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				s.logger.WarnContext(ctx, "health: worker pollers", "error", err)
				failed = true
				return
			}
			counts[q] = n
		}()
	}
	wg.Wait()
	if failed {
		return unknown
	}

	w := &ajsv1.WorkerHealth{ActiveJobs: int32(len(active))}
	for _, job := range active {
		if counts[queues[job]] > 0 {
			w.ActiveJobsWithWorkers++
		} else if len(w.JobsWithoutWorkers) < maxJobsWithoutShown {
			w.JobsWithoutWorkers = append(w.JobsWithoutWorkers, job)
		}
	}
	switch {
	case w.ActiveJobsWithWorkers == w.ActiveJobs:
		w.State = ajsv1.HealthState_HEALTH_STATE_OK
	case w.ActiveJobsWithWorkers > 0:
		w.State = ajsv1.HealthState_HEALTH_STATE_DEGRADED
	default:
		w.State = ajsv1.HealthState_HEALTH_STATE_DOWN
	}
	return w
}

func distinct(m map[string]string) []string {
	var out []string
	for _, v := range m {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}

// activeJobs are the names, sorted, of the jobs with a pending, running or
// cancelling run, or a scheduled run due within an hour.
func (s *InsightsServer) activeJobs(ctx context.Context, nsID uuid.UUID, now time.Time) ([]string, error) {
	live, err := s.q.ListJobsWithLiveRuns(ctx, nsID)
	if err != nil {
		return nil, fmt.Errorf("list jobs with live runs: %w", err)
	}
	set := map[string]bool{}
	for _, j := range live {
		set[j.Name] = true
	}

	rows, err := s.q.ListNamespaceSchedules(ctx, nsID)
	if err != nil {
		return nil, fmt.Errorf("list schedules: %w", err)
	}
	// Each calendar is loaded once, from yesterday in UTC.
	y := now.UTC().AddDate(0, 0, -1)
	from := calendar.Date{Year: y.Year(), Month: y.Month(), Day: y.Day()}
	cals := map[uuid.UUID]*schedules.CalendarData{}
	for _, r := range rows {
		row := r.JobSchedule
		if row.Paused || set[r.JobName] {
			continue
		}
		var cal *schedules.CalendarData
		if row.CalendarID != nil {
			if cal = cals[*row.CalendarID]; cal == nil {
				cd, err := schedules.LoadCalendar(ctx, s.q, nsID, *row.CalendarID, from)
				if err != nil {
					s.logger.WarnContext(ctx, "health: load calendar", "job", r.JobName, "error", err)
					continue
				}
				cal = &cd
				cals[*row.CalendarID] = cal
			}
		}
		w, _, err := schedules.BuildWanted(row, cal, now)
		if err != nil {
			s.logger.WarnContext(ctx, "health: build schedule", "job", r.JobName, "error", err)
			continue
		}
		times, _, err := schedules.RunTimes(w, now, now.Add(scheduleDueWindow), 1)
		if err != nil {
			s.logger.WarnContext(ctx, "health: schedule run times", "job", r.JobName, "error", err)
			continue
		}
		if len(times) > 0 {
			set[r.JobName] = true
		}
	}
	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	slices.Sort(names)
	return names, nil
}
