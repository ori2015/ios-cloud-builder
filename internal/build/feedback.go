package build

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

const feedbackTimeout = 20 * time.Minute

// FetchFeedback asks the central builder for the newest TestFlight crash
// submissions of this project's registered bundle (tester comment, device
// details and crash log) and saves the decrypted report in outputDir. No
// source snapshot is pushed: the protected job reads App Store Connect only.
func (c *Coordinator) FetchFeedback(parent context.Context, outputDir string) (string, error) {
	if !c.config.IsCentral() {
		return "", errors.New("TestFlight feedback is available only with the central backend")
	}
	if err := c.config.Validate(); err != nil {
		return "", err
	}
	identity, err := centralIdentity(c.config)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(parent, feedbackTimeout)
	defer cancel()

	buildID := uuid.NewString()
	owner, repo, workflow := c.config.Builder.Owner, c.config.Builder.Repo, c.config.Builder.Workflow
	inputs := centralDispatchInputs(c.config, buildID, false, false)
	inputs["operation"] = "feedback"
	if err := c.github.TriggerWorkflow(ctx, owner, repo, workflow, inputs); err != nil {
		return "", fmt.Errorf("failed to trigger central workflow: %w", err)
	}
	run, err := c.github.PollForWorkflowStart(ctx, owner, repo, workflow, buildID, 2*time.Minute)
	if err != nil {
		c.cancelCentralRunByBuildID(owner, repo, workflow, buildID)
		return "", fmt.Errorf("central workflow failed to start: %w", err)
	}
	fmt.Fprintf(os.Stderr, "Reading TestFlight feedback: %s\n", run.HTMLURL)
	runID := run.ID
	run, err = c.github.PollForWorkflowCompletion(ctx, owner, repo, runID, feedbackTimeout, nil)
	if err != nil {
		c.cancelCentralRun(owner, repo, runID, buildID)
		return "", fmt.Errorf("feedback run did not complete: %w", err)
	}
	artifact, err := c.github.PollForRunArtifact(ctx, owner, repo, run.ID, centralArtifactPrefix+buildID, artifactIndexTimeout)
	if err != nil {
		return "", fmt.Errorf("encrypted feedback report unavailable (run concluded %s): %w", run.Conclusion, err)
	}
	defer c.deleteCentralArtifact(owner, repo, artifact.ID)
	contents, err := c.downloadCentralArtifact(ctx, owner, repo, artifact)
	if err != nil {
		return "", err
	}
	plaintext, err := decryptBounded(identity, contents.log, maxLogCiphertextSize)
	if err != nil {
		return "", fmt.Errorf("decrypt feedback report: %w", err)
	}
	path := filepath.Join(outputDir, "testflight-feedback-"+time.Now().UTC().Format("20060102T150405Z")+".txt")
	if err := os.MkdirAll(outputDir, 0700); err != nil {
		return "", fmt.Errorf("create feedback output directory: %w", err)
	}
	if err := atomicWritePrivate(path, plaintext); err != nil {
		return "", fmt.Errorf("save decrypted feedback report: %w", err)
	}
	if run.Conclusion != "success" {
		reason := strings.TrimSpace(string(plaintext))
		if i := strings.LastIndex(reason, "ERROR: "); i >= 0 {
			reason = strings.TrimSpace(reason[i+len("ERROR: "):])
		}
		return path, fmt.Errorf("feedback run concluded %s: %s (report: %s)", run.Conclusion, reason, path)
	}
	return path, nil
}
