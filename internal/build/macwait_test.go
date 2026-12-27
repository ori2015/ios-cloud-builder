package build

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/MobAI-App/ios-builder/internal/github"
)

type fakeAttempt struct {
	status, conclusion string
	jobs               []github.Job
}

// fakeRun answers with one attempt after another; a rerun moves on.
type fakeRun struct {
	attempts []fakeAttempt
	reruns   int
	rerunErr error
	// stale is how many reads after a rerun still show the old attempt.
	stale int
	lag   int
	// badReads is how many status reads fail first.
	badReads int
	// cancels counts cancel requests; each ends the current attempt as cancelled.
	cancels int
}

func (f *fakeRun) current() int {
	if f.lag > 0 {
		return f.reruns - 1
	}
	return f.reruns
}

func (f *fakeRun) GetWorkflowRun(context.Context, string, string, int64) (*github.WorkflowRun, error) {
	if f.badReads > 0 {
		f.badReads--
		return nil, errors.New("502")
	}
	a := f.attempts[f.current()]
	return &github.WorkflowRun{ID: 7, Status: a.status, Conclusion: a.conclusion, RunAttempt: f.current() + 1}, nil
}

func (f *fakeRun) ListRunJobs(context.Context, string, string, int64) ([]github.Job, error) {
	jobs := f.attempts[f.current()].jobs
	if f.lag > 0 {
		f.lag--
	}
	return jobs, nil
}

func (f *fakeRun) RerunFailedJobs(context.Context, string, string, int64) error {
	if f.rerunErr != nil {
		return f.rerunErr
	}
	f.reruns++
	f.lag = f.stale
	return nil
}

func (f *fakeRun) CancelWorkflowRun(context.Context, string, string, int64) error {
	f.cancels++
	a := &f.attempts[f.current()]
	a.status, a.conclusion = "completed", "cancelled"
	jobs := append([]github.Job{}, a.jobs...)
	for i := range jobs {
		if jobs[i].Status != "completed" {
			jobs[i].Status, jobs[i].Conclusion = "completed", "cancelled"
		}
	}
	a.jobs = jobs
	return nil
}

func quickPolls(t *testing.T) {
	t.Helper()
	poll, queue, retry := centralPollInterval, centralQueueInterval, macRetryDelay
	centralPollInterval, centralQueueInterval, macRetryDelay = time.Millisecond, time.Millisecond, time.Millisecond
	t.Cleanup(func() { centralPollInterval, centralQueueInterval, macRetryDelay = poll, queue, retry })
}

var (
	builtJob   = github.Job{Name: "build", Status: "completed", Conclusion: "success", RunnerName: "mac 1", Steps: []github.JobStep{{Name: "x"}}}
	starvedJob = github.Job{Name: "sign-and-deploy", Status: "completed", Conclusion: "cancelled"}
	brokenJob  = github.Job{Name: "sign-and-deploy", Status: "completed", Conclusion: "failure", RunnerName: "mac 2", Steps: []github.JobStep{{Name: "x"}}}
	skippedJob = github.Job{Name: "sign-adhoc", Status: "completed", Conclusion: "skipped"}
)

func waitOn(f *fakeRun, timeout, macWait time.Duration) (*github.WorkflowRun, error) {
	c := &Coordinator{progress: NewProgress(io.Discard)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.waitForCentralRun(ctx, f, "o", "r", 7, timeout, macWait)
}

func TestWaitAsksAgainUntilAMacIsFree(t *testing.T) {
	quickPolls(t)
	starved := fakeAttempt{"completed", "failure", []github.Job{builtJob, starvedJob, skippedJob}}
	f := &fakeRun{stale: 3, attempts: []fakeAttempt{starved, starved, starved, {"completed", "success", []github.Job{builtJob, skippedJob}}}}
	run, err := waitOn(f, time.Minute, time.Minute)
	if err != nil || run.Conclusion != "success" || f.reruns != 3 {
		t.Fatalf("run = %+v, err = %v, reruns = %d", run, err, f.reruns)
	}
}

func TestWaitNeverRepeatsAJobThatRan(t *testing.T) {
	quickPolls(t)
	for name, attempt := range map[string]fakeAttempt{
		"real failure":      {"completed", "failure", []github.Job{builtJob, brokenJob}},
		"failure and queue": {"completed", "failure", []github.Job{brokenJob, starvedJob}},
		"cancelled by hand": {"completed", "cancelled", []github.Job{builtJob, starvedJob}},
	} {
		f := &fakeRun{attempts: []fakeAttempt{attempt}}
		run, err := waitOn(f, time.Minute, time.Minute)
		if err != nil || run.Conclusion != attempt.conclusion || f.reruns != 0 {
			t.Errorf("%s: run = %+v, err = %v, reruns = %d", name, run, err, f.reruns)
		}
	}
}

func TestWaitTellsARefusalFromAShortage(t *testing.T) {
	quickPolls(t)
	started := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)
	for name, test := range map[string]struct {
		took   time.Duration
		reruns int
	}{
		"environment refused the branch": {2 * time.Second, 0},
		"no machine took the job":        {15 * time.Minute, 1},
	} {
		job := starvedJob
		job.StartedAt, job.CompletedAt = started, started.Add(test.took)
		f := &fakeRun{attempts: []fakeAttempt{
			{"completed", "failure", []github.Job{builtJob, job}},
			{"completed", "success", []github.Job{builtJob}},
		}}
		if _, err := waitOn(f, time.Minute, time.Minute); err != nil || f.reruns != test.reruns {
			t.Errorf("%s: err = %v, reruns = %d, want %d", name, err, f.reruns, test.reruns)
		}
	}
}

func TestWaitLimits(t *testing.T) {
	quickPolls(t)
	queued := &fakeRun{attempts: []fakeAttempt{{"queued", "", []github.Job{{Status: "queued"}}}}}
	if _, err := waitOn(queued, time.Millisecond, 30*time.Millisecond); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("queueing must use up the Mac wait, not the build timeout: %v", err)
	}
	working := &fakeRun{attempts: []fakeAttempt{{"in_progress", "", []github.Job{{Status: "in_progress"}}}}}
	if _, err := waitOn(working, 30*time.Millisecond, time.Minute); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a long build must hit its timeout: %v", err)
	}
	refused := &fakeRun{rerunErr: errors.New("refused"), attempts: []fakeAttempt{{"completed", "failure", []github.Job{starvedJob}}}}
	if _, err := waitOn(refused, time.Minute, time.Minute); err == nil || err.Error() != "refused" {
		t.Errorf("a refused rerun must end with its reason: %v", err)
	}
}

func TestWaitSurvivesShortOutages(t *testing.T) {
	quickPolls(t)
	done := []fakeAttempt{{"completed", "success", []github.Job{builtJob}}}
	if _, err := waitOn(&fakeRun{attempts: done, badReads: maxStatusErrors - 1}, time.Minute, time.Minute); err != nil {
		t.Errorf("a short outage ended the wait: %v", err)
	}
	if _, err := waitOn(&fakeRun{attempts: done, badReads: maxStatusErrors}, time.Minute, time.Minute); err == nil {
		t.Error("a lasting outage must end the wait")
	}
}

func TestWaitAsksForAnotherMacBeforeGitHubGivesUp(t *testing.T) {
	quickPolls(t)
	old := macPatience
	macPatience = 10 * time.Millisecond
	t.Cleanup(func() { macPatience = old })
	waiting := fakeAttempt{"queued", "", []github.Job{builtJob, {Name: "sign-and-deploy", Status: "queued"}}}
	f := &fakeRun{stale: 2, attempts: []fakeAttempt{waiting, waiting, {"completed", "success", []github.Job{builtJob}}}}
	run, err := waitOn(f, time.Minute, time.Minute)
	if err != nil || run.Conclusion != "success" || f.reruns != 2 || f.cancels != 2 {
		t.Fatalf("run = %+v, err = %v, reruns = %d, cancels = %d", run, err, f.reruns, f.cancels)
	}
}

func TestWaitDoesNotCancelARunWithAMac(t *testing.T) {
	quickPolls(t)
	old := macPatience
	macPatience = time.Millisecond
	t.Cleanup(func() { macPatience = old })
	for name, jobs := range map[string][]github.Job{
		"working":            {{Name: "build", Status: "in_progress", RunnerName: "mac 1"}},
		"working and queued": {{Name: "build", Status: "in_progress", RunnerName: "mac 1"}, {Name: "other", Status: "queued"}},
		"between jobs":       {builtJob},
	} {
		f := &fakeRun{attempts: []fakeAttempt{{"in_progress", "", jobs}}}
		_, _ = waitOn(f, 40*time.Millisecond, 40*time.Millisecond)
		if f.cancels != 0 {
			t.Errorf("%s: the run was cancelled", name)
		}
	}
}

func TestStoppedWithoutMacAfterOwnCancel(t *testing.T) {
	arrived := github.Job{Name: "build", Status: "completed", Conclusion: "cancelled", RunnerName: "mac 1", Steps: []github.JobStep{{Name: "x"}}}
	run := &github.WorkflowRun{Conclusion: "cancelled"}
	if !stoppedWithoutMac(run, []github.Job{arrived}, true) {
		t.Error("a Mac that arrived while the run was cancelled here must be asked for again")
	}
	if stoppedWithoutMac(run, []github.Job{arrived}, false) || stoppedWithoutMac(run, []github.Job{brokenJob}, true) {
		t.Error("a run stopped by someone else, or a real failure, must not be repeated")
	}
}
