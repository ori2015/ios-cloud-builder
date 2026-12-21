package runner

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/MobAI-App/ios-builder/internal/snapshot"
)

var (
	sourceRepositoryPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9._-]{1,100}$`)
	snapshotRefPattern      = regexp.MustCompile(`^refs/ios-builder/jobs/[0-9a-f]{32}/[0-9a-f-]{36}$`)
	commitSHAPattern        = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// FetchSourceOptions names the one private snapshot the build job may fetch.
type FetchSourceOptions struct {
	SourceRoot string
	Repository string
	Ref        string
	BuildID    string
	Token      string
	// RemoteURL overrides the GitHub URL derived from Repository. Tests only.
	RemoteURL string
}

// FetchPrivateSnapshot replaces actions/checkout for the private source.
// actions/checkout prints the fetched commit's subject ("HEAD is now at ..."),
// and that subject would be a private commit message whenever the ref points
// at anything but a builder snapshot. Here every Git command runs with its
// output captured and discarded, the credential lives only in this process's
// environment, and the commit is accepted only when its whole message is the
// snapshot message for this build. Errors are fixed sentences that name no
// repository, ref or commit.
func FetchPrivateSnapshot(ctx context.Context, opts *FetchSourceOptions) error {
	if !filepath.IsAbs(opts.SourceRoot) || !sourceRepositoryPattern.MatchString(opts.Repository) ||
		!snapshotRefPattern.MatchString(opts.Ref) || !buildIDPattern.MatchString(opts.BuildID) ||
		!strings.HasSuffix(opts.Ref, "/"+opts.BuildID) {
		return fmt.Errorf("invalid private source arguments")
	}
	if opts.Token == "" || strings.ContainsAny(opts.Token, "\r\n") {
		return fmt.Errorf("private source credential is missing")
	}
	if entries, err := os.ReadDir(opts.SourceRoot); err == nil && len(entries) > 0 {
		return fmt.Errorf("private source directory is not empty")
	} else if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("private source directory is unreadable")
	}
	if err := os.MkdirAll(opts.SourceRoot, 0700); err != nil {
		return fmt.Errorf("create private source directory")
	}
	remote := opts.RemoteURL
	if remote == "" {
		remote = "https://github.com/" + opts.Repository + ".git"
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + opts.Token))
	// GIT_CONFIG_* values are read from the environment only; nothing is
	// written to .git/config, so verify-checkout still finds no credential.
	authEnv := []string{
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http.https://github.com/.extraheader",
		"GIT_CONFIG_VALUE_0=AUTHORIZATION: basic " + basic,
	}
	steps := []struct {
		args []string
		auth bool
	}{
		{args: []string{"init", "--quiet"}},
		{args: []string{"fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--depth=1", remote, "+" + opts.Ref + ":refs/remotes/snapshot/build"}, auth: true},
	}
	for _, step := range steps {
		if _, err := quietGit(ctx, opts.SourceRoot, step.args, step.auth, authEnv); err != nil {
			return fmt.Errorf("fetch the private snapshot")
		}
	}
	sha, err := quietGit(ctx, opts.SourceRoot, []string{"rev-parse", "--verify", "refs/remotes/snapshot/build^{commit}"}, false, nil)
	if err != nil || !commitSHAPattern.MatchString(sha) {
		return fmt.Errorf("fetch the private snapshot")
	}
	message, err := quietGit(ctx, opts.SourceRoot, []string{"show", "-s", "--format=%B", sha}, false, nil)
	if err != nil {
		return fmt.Errorf("read the private snapshot")
	}
	if message != snapshot.CommitMessage(opts.BuildID) {
		return fmt.Errorf("the private ref is not a builder snapshot for this build; dispatch builds only through the Builder CLI")
	}
	if _, err := quietGit(ctx, opts.SourceRoot, []string{"-c", "advice.detachedHead=false", "checkout", "--quiet", "--detach", sha}, false, nil); err != nil {
		return fmt.Errorf("check out the private snapshot")
	}
	return nil
}

// quietGit runs git with all output captured. Only trimmed stdout is returned,
// and callers never print it or the error text.
func quietGit(ctx context.Context, dir string, args []string, auth bool, authEnv []string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	env := append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_LFS_SKIP_SMUDGE=1",
		"GIT_ASKPASS=",
		"GCM_INTERACTIVE=never",
	)
	if auth {
		env = append(env, authEnv...)
	}
	cmd.Env = env
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = nil
	err := cmd.Run()
	return strings.TrimSpace(stdout.String()), err
}
