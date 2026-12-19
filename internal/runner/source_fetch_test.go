package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MobAI-App/ios-builder/internal/snapshot"
)

const (
	fetchBuildID   = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	fetchNamespace = "0123456789abcdef0123456789abcdef"
)

func gitFixture(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Example", "GIT_AUTHOR_EMAIL=dev@example.com",
		"GIT_COMMITTER_NAME=Example", "GIT_COMMITTER_EMAIL=dev@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// privateRemote creates a bare repository whose snapshot ref points at a
// commit with the given message, and returns its file URL and the ref.
func privateRemote(t *testing.T, message string) (string, string) {
	t.Helper()
	work := t.TempDir()
	gitFixture(t, work, "init", "--quiet")
	if err := os.WriteFile(filepath.Join(work, "pubspec.yaml"), []byte("name: example\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitFixture(t, work, "add", ".")
	gitFixture(t, work, "commit", "--quiet", "-m", message)
	bare := filepath.Join(t.TempDir(), "private.git")
	gitFixture(t, work, "clone", "--quiet", "--bare", work, bare)
	ref := snapshot.RefForNamespace(fetchNamespace, fetchBuildID)
	gitFixture(t, bare, "update-ref", ref, "HEAD")
	return "file://" + bare, ref
}

func fetchOptions(t *testing.T, remote, ref string) *FetchSourceOptions {
	return &FetchSourceOptions{
		SourceRoot: filepath.Join(t.TempDir(), "source"),
		Repository: "example-owner/private-app",
		Ref:        ref,
		BuildID:    fetchBuildID,
		Token:      "ghs_exampletoken",
		RemoteURL:  remote,
	}
}

func TestFetchPrivateSnapshotChecksOutSnapshotWithoutCredentials(t *testing.T) {
	remote, ref := privateRemote(t, snapshot.CommitMessage(fetchBuildID))
	opts := fetchOptions(t, remote, ref)
	if err := FetchPrivateSnapshot(context.Background(), opts); err != nil {
		t.Fatalf("fetch snapshot: %v", err)
	}
	if _, err := os.Stat(filepath.Join(opts.SourceRoot, "pubspec.yaml")); err != nil {
		t.Fatalf("snapshot not checked out: %v", err)
	}
	if err := VerifyCheckoutNoCredentials(opts.SourceRoot); err != nil {
		t.Fatalf("fetch left a credential behind: %v", err)
	}
	config, err := os.ReadFile(filepath.Join(opts.SourceRoot, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(config), "private.git") || strings.Contains(string(config), "private-app") {
		t.Fatalf("fetch recorded the private remote in git config:\n%s", config)
	}
}

// Regression: a run dispatched on a real commit printed
// "HEAD is now at <sha> <private commit message>" to the public log.
func TestFetchPrivateSnapshotRefusesNonSnapshotCommitWithoutNamingIt(t *testing.T) {
	const private = "Add private feature to secret app"
	remote, ref := privateRemote(t, private)
	opts := fetchOptions(t, remote, ref)
	err := FetchPrivateSnapshot(context.Background(), opts)
	if err == nil {
		t.Fatal("a commit that is not this build's snapshot was accepted")
	}
	if strings.Contains(err.Error(), "private feature") || strings.Contains(err.Error(), ref) {
		t.Fatalf("error exposes private metadata: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(opts.SourceRoot, "pubspec.yaml")); statErr == nil {
		t.Fatal("refused commit was checked out")
	}
}

func TestFetchPrivateSnapshotRefusesAnotherBuildsSnapshot(t *testing.T) {
	remote, ref := privateRemote(t, snapshot.CommitMessage("11111111-2222-4333-8444-555555555555"))
	if err := FetchPrivateSnapshot(context.Background(), fetchOptions(t, remote, ref)); err == nil {
		t.Fatal("another build's snapshot was accepted")
	}
}

func TestFetchPrivateSnapshotValidatesArguments(t *testing.T) {
	remote, ref := privateRemote(t, snapshot.CommitMessage(fetchBuildID))
	cases := map[string]func(*FetchSourceOptions){
		"relative source": func(o *FetchSourceOptions) { o.SourceRoot = "source" },
		"bad repository":  func(o *FetchSourceOptions) { o.Repository = "owner/repo;rm" },
		"branch ref":      func(o *FetchSourceOptions) { o.Ref = "refs/heads/main" },
		"ref of other id": func(o *FetchSourceOptions) { o.BuildID = "11111111-2222-4333-8444-555555555555" },
		"no token":        func(o *FetchSourceOptions) { o.Token = "" },
		"non-empty source": func(o *FetchSourceOptions) {
			_ = os.MkdirAll(o.SourceRoot, 0700)
			_ = os.WriteFile(filepath.Join(o.SourceRoot, "planted"), nil, 0600)
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			opts := fetchOptions(t, remote, ref)
			mutate(opts)
			if err := FetchPrivateSnapshot(context.Background(), opts); err == nil {
				t.Fatal("invalid arguments were accepted")
			}
		})
	}
}
