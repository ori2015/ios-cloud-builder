package build

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/MobAI-App/ios-builder/internal/github"
)

// DefaultMacWait is how long a central build keeps asking for a free Mac. It
// stays below the 24 hours after which signing refuses an older intermediate.
const DefaultMacWait = 12 * time.Hour

// maxStatusErrors is how many failed status reads in a row are survived.
const maxStatusErrors = 8

// refusedWithin tells a job GitHub refused from one no machine took. A refusal, such as a branch that may not
// use a protected environment, fails within seconds; a job without a machine fails after about 15 minutes.
const refusedWithin = time.Minute

// Variables so tests can poll quickly.
var (
	centralPollInterval  = 5 * time.Second
	centralQueueInterval = 15 * time.Second
	macRetryDelay        = 30 * time.Second
	// macPatience is how long a job may stay without a machine before the run is cancelled and asked for
	// again. GitHub can leave one job waiting for its full 15 minutes while it gives a Mac to another job
	// sent in the same second, and the repeated request then starts at once. The wait doubles each time,
	// so a real shortage soon falls back to GitHub's own limit.
	macPatience = 90 * time.Second
)

// statusTimeout bounds one status read, so a hung connection cannot stall a
// wait that may last for hours.
const statusTimeout = time.Minute

// runAPI is the part of the GitHub client that waiting needs.
type runAPI interface {
	GetWorkflowRun(ctx context.Context, owner, repo string, runID int64) (*github.WorkflowRun, error)
	ListRunJobs(ctx context.Context, owner, repo string, runID int64) ([]github.Job, error)
	RerunFailedJobs(ctx context.Context, owner, repo string, runID int64) error
	CancelWorkflowRun(ctx context.Context, owner, repo string, runID int64) error
}

func readRun(ctx context.Context, api runAPI, owner, repo string, runID int64) (*github.WorkflowRun, []github.Job, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	run, err := api.GetWorkflowRun(ctx, owner, repo, runID)
	if err != nil {
		return nil, nil, err
	}
	jobs, err := api.ListRunJobs(ctx, owner, repo, runID)
	return run, jobs, err
}

// waitForCentralRun waits for a run to complete. GitHub fails a job that no
// hosted Mac took within about 15 minutes; such a run is continued from that
// job, again and again, until macWait has passed. timeout counts only while a
// machine is working.
func (c *Coordinator) waitForCentralRun(ctx context.Context, api runAPI, owner, repo string, runID int64, timeout, macWait time.Duration) (*github.WorkflowRun, error) {
	var working, waiting time.Duration
	finishedAttempt, failures, refusals, retries := 0, 0, 0, 0
	patience, cancelled := macPatience, 0
	var queued time.Duration
	last := time.Now()
	for {
		run, jobs, runErr := readRun(ctx, api, owner, repo, runID)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		now := time.Now()
		elapsed := now.Sub(last)
		last = now
		interval := centralPollInterval
		if runErr != nil {
			failures++
			if failures >= maxStatusErrors {
				return nil, runErr
			}
		} else {
			failures = 0
			if run.Status == "completed" && run.RunAttempt > finishedAttempt {
				if !stoppedWithoutMac(run, jobs, cancelled == run.RunAttempt) || waiting >= macWait {
					return run, nil
				}
				retries++
				c.progress.Update(PhaseBuilding, fmt.Sprintf("No free Mac at GitHub. Asking again (%d), waited %s so far...", retries, waiting.Round(time.Minute)))
				if err := pause(ctx, macRetryDelay); err != nil {
					return nil, err
				}
				if err := api.RerunFailedJobs(ctx, owner, repo, runID); err != nil {
					// Nothing changed at GitHub: the same finished attempt is tried again.
					c.progress.Warn(err.Error())
					refusals++
					if refusals >= maxStatusErrors {
						return nil, err
					}
				} else {
					refusals = 0
					finishedAttempt = run.RunAttempt
					queued = 0
				}
				waiting += time.Since(last)
				last = time.Now()
				continue
			}
			if step, total := runningStep(jobs); hasMac(jobs) {
				working += elapsed
				queued = 0
				if step != nil {
					c.progress.UpdateStep(step.Name, step.Number, total, time.Since(step.StartedAt))
				}
			} else {
				waiting += elapsed
				queued += elapsed
				interval = centralQueueInterval
				if queued >= patience && cancelled < run.RunAttempt && run.RunAttempt > finishedAttempt && allQueuedWithoutMac(jobs) {
					if err := api.CancelWorkflowRun(ctx, owner, repo, runID); err != nil {
						c.progress.Warn(err.Error())
					} else {
						cancelled = run.RunAttempt
						patience *= 2
					}
				}
			}
			if working >= timeout {
				return nil, fmt.Errorf("the build ran longer than %s: %w", timeout, context.DeadlineExceeded)
			}
			if waiting >= macWait {
				return nil, errors.New("no free Mac at GitHub within " + macWait.String())
			}
		}
		if err := pause(ctx, interval); err != nil {
			return nil, err
		}
	}
}

// stoppedWithoutMac reports whether a run failed only because no machine took
// a job. A job that ran, even for one step, makes it a real failure, and a run
// someone else cancelled is never repeated. cancelledHere marks an attempt this
// client cancelled because no machine took it; a machine that arrived in the same
// moment was stopped by that, so its cancelled job is repeated too.
func stoppedWithoutMac(run *github.WorkflowRun, jobs []github.Job, cancelledHere bool) bool {
	if run.Conclusion != "failure" && (run.Conclusion != "cancelled" || !cancelledHere) {
		return false
	}
	starved := false
	for i := range jobs {
		switch jobs[i].Conclusion {
		case "success", "skipped":
		case "failure", "cancelled":
			stoppedHere := cancelledHere && jobs[i].Conclusion == "cancelled"
			if !stoppedHere && (jobs[i].RunnerName != "" || len(jobs[i].Steps) > 0) {
				return false
			}
			if !stoppedHere && refused(&jobs[i]) {
				return false
			}
			starved = true
		default:
			return false
		}
	}
	return starved
}

// refused reports whether GitHub failed a job at once instead of waiting for a machine. Asking again gets the
// same answer.
func refused(job *github.Job) bool {
	return !job.StartedAt.IsZero() && !job.CompletedAt.IsZero() && job.CompletedAt.Sub(job.StartedAt) < refusedWithin
}

// allQueuedWithoutMac reports whether the unfinished jobs all still wait for a machine.
func allQueuedWithoutMac(jobs []github.Job) bool {
	waiting := false
	for i := range jobs {
		if jobs[i].Status == "completed" {
			continue
		}
		if jobs[i].Status != "queued" || jobs[i].RunnerName != "" {
			return false
		}
		waiting = true
	}
	return waiting
}

func hasMac(jobs []github.Job) bool {
	for i := range jobs {
		if jobs[i].Status == "in_progress" {
			return true
		}
	}
	return false
}

func runningStep(jobs []github.Job) (step *github.JobStep, total int) {
	for i := range jobs {
		for j := range jobs[i].Steps {
			if jobs[i].Steps[j].Status == "in_progress" {
				return &jobs[i].Steps[j], len(jobs[i].Steps)
			}
		}
	}
	return nil, 0
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
