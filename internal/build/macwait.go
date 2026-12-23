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

// Variables so tests can poll quickly.
var (
	centralPollInterval  = 5 * time.Second
	centralQueueInterval = 15 * time.Second
	macRetryDelay        = 30 * time.Second
)

// statusTimeout bounds one status read, so a hung connection cannot stall a
// wait that may last for hours.
const statusTimeout = time.Minute

// runAPI is the part of the GitHub client that waiting needs.
type runAPI interface {
	GetWorkflowRun(ctx context.Context, owner, repo string, runID int64) (*github.WorkflowRun, error)
	ListRunJobs(ctx context.Context, owner, repo string, runID int64) ([]github.Job, error)
	RerunFailedJobs(ctx context.Context, owner, repo string, runID int64) error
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
				if !stoppedWithoutMac(run, jobs) || waiting >= macWait {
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
				}
				waiting += time.Since(last)
				last = time.Now()
				continue
			}
			if step, total := runningStep(jobs); hasMac(jobs) {
				working += elapsed
				if step != nil {
					c.progress.UpdateStep(step.Name, step.Number, total, time.Since(step.StartedAt))
				}
			} else {
				waiting += elapsed
				interval = centralQueueInterval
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
// someone cancelled is never repeated.
func stoppedWithoutMac(run *github.WorkflowRun, jobs []github.Job) bool {
	if run.Conclusion != "failure" {
		return false
	}
	starved := false
	for i := range jobs {
		switch jobs[i].Conclusion {
		case "success", "skipped":
		case "failure", "cancelled":
			if jobs[i].RunnerName != "" || len(jobs[i].Steps) > 0 {
				return false
			}
			starved = true
		default:
			return false
		}
	}
	return starved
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
