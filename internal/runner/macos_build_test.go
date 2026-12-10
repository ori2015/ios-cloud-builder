package runner

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/MobAI-App/ios-builder/internal/registry"
)

func macOSProject(script, artifact string) *registry.Project {
	return &registry.Project{
		Owner: "private-owner", Repo: "private-repo", IOSPath: ".", Configuration: "Release",
		FrameworkHint: "native", SnapshotNamespace: "11111111111111111111111111111111",
		MacOSBuildScript: script, MacOSArtifact: artifact,
	}
}

func resolveWith(t *testing.T, operation string, project *registry.Project) (string, string, error) {
	t.Helper()
	in := validInputs(t)
	in.Operation = operation
	value := registry.New()
	if err := value.Put(in.ProjectID, project); err != nil {
		t.Fatal(err)
	}
	data, _ := value.Marshal()
	outputPath := filepath.Join(t.TempDir(), "github-output")
	if err := os.WriteFile(outputPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var commands bytes.Buffer
	err := ResolveProject(&in, string(data), outputPath, &commands)
	output, _ := os.ReadFile(outputPath)
	return string(output), commands.String(), err
}

func TestResolveProjectMacOSOperationMatchesProjectKind(t *testing.T) {
	output, commands, err := resolveWith(t, OperationMacOS, macOSProject("scripts/build.sh", "dist/App.zip"))
	if err != nil {
		t.Fatalf("macOS project rejected for the macos operation: %v", err)
	}
	for _, line := range []string{"macos_build_script=scripts/build.sh\n", "macos_artifact=dist/App.zip\n"} {
		if !strings.Contains(output, line) {
			t.Errorf("trusted output missing %q", line)
		}
	}
	if !strings.Contains(commands, "::add-mask::dist/App.zip") {
		t.Error("macOS artifact path is not masked")
	}
	// An iOS operation on a macOS project would look for an iOS project that is not there.
	for _, operation := range []string{OperationBuild, OperationTest, OperationScreenshots} {
		if _, _, err := resolveWith(t, operation, macOSProject("scripts/build.sh", "dist/App.zip")); err == nil {
			t.Errorf("%s accepted a macOS project", operation)
		}
	}
	// The macos operation would otherwise run a script the project never registered.
	ios := &registry.Project{Owner: "o", Repo: "r", IOSPath: "ios", Configuration: "Debug", FrameworkHint: "auto", SnapshotNamespace: "11111111111111111111111111111111"}
	if _, _, err := resolveWith(t, OperationMacOS, ios); err == nil {
		t.Error("macos operation accepted an iOS project")
	}
}

func TestRegistryMacOSPaths(t *testing.T) {
	cases := []struct {
		script, artifact string
		ok               bool
	}{
		{"scripts/build.sh", "dist/App.zip", true},
		{"scripts/build.sh", "", false},
		{"", "dist/App.zip", false},
		{"../build.sh", "dist/App.zip", false},
		{".git/hooks/x", "dist/App.zip", false},
		{"scripts/build.sh", "/tmp/App.zip", false},
		{"scripts/build.sh", ".", false},
	}
	for _, c := range cases {
		err := macOSProject(c.script, c.artifact).Validate()
		if (err == nil) != c.ok {
			t.Errorf("Validate(%q, %q) = %v, want ok=%v", c.script, c.artifact, err, c.ok)
		}
	}
}

type macOSFixture struct {
	options   *MacOSBuildOptions
	encrypted string
	identity  *age.X25519Identity
}

func newMacOSFixture(t *testing.T, script string) *macOSFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the macOS build script runs under /bin/bash")
	}
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("/bin/bash unavailable")
	}
	temp := t.TempDir()
	source := filepath.Join(temp, "source")
	for _, dir := range []string{filepath.Join(source, ".git"), filepath.Join(source, "scripts")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(source, "scripts", "build.sh"), []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(temp, "private-output")
	return &macOSFixture{
		options: &MacOSBuildOptions{
			SourceRoot: source, Script: "scripts/build.sh", Artifact: "dist/App.zip",
			LogPath: filepath.Join(private, "build.log"), ArtifactPath: filepath.Join(private, "App.ipa"),
			Timeout: time.Minute,
		},
		encrypted: filepath.Join(temp, "encrypted"),
		identity:  identity,
	}
}

func (f *macOSFixture) run() error {
	return ExecuteMacOSBuildSecure(context.Background(), f.options, f.identity.Recipient().String(), f.encrypted)
}

func (f *macOSFixture) decrypt(t *testing.T, name string) string {
	t.Helper()
	ciphertext, err := os.Open(filepath.Join(f.encrypted, name))
	if err != nil {
		t.Fatalf("missing %s: %v", name, err)
	}
	defer ciphertext.Close()
	reader, err := age.Decrypt(ciphertext, f.identity)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(plaintext)
}

func TestExecuteMacOSBuildReturnsTheScriptArtifactEncrypted(t *testing.T) {
	f := newMacOSFixture(t, "mkdir -p dist\necho compiling\nprintf 'app-bytes' > dist/App.zip\n")
	if err := f.run(); err != nil {
		t.Fatalf("build failed: %v", err)
	}
	if got := f.decrypt(t, "App.ipa.age"); got != "app-bytes" {
		t.Errorf("artifact = %q", got)
	}
	if log := f.decrypt(t, "build.log.age"); !strings.Contains(log, "compiling") {
		t.Errorf("script output missing from private log: %q", log)
	}
	for _, plaintext := range []string{f.options.LogPath, f.options.ArtifactPath} {
		if _, err := os.Stat(plaintext); !os.IsNotExist(err) {
			t.Errorf("plaintext %s left behind", plaintext)
		}
	}
}

func TestExecuteMacOSBuildFailureReturnsOnlyTheLog(t *testing.T) {
	f := newMacOSFixture(t, "mkdir -p dist\nprintf 'half' > dist/App.zip\necho broken >&2\nexit 3\n")
	if err := f.run(); err != ErrBuildFailed {
		t.Fatalf("err = %v, want ErrBuildFailed", err)
	}
	if _, err := os.Stat(filepath.Join(f.encrypted, "App.ipa.age")); !os.IsNotExist(err) {
		t.Error("a failed build returned an artifact")
	}
	if log := f.decrypt(t, "build.log.age"); !strings.Contains(log, "broken") {
		t.Errorf("failure output missing from private log: %q", log)
	}
}

func TestExecuteMacOSBuildRejectsArtifactOutsideCheckout(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("not project output"), 0600); err != nil {
		t.Fatal(err)
	}
	f := newMacOSFixture(t, "mkdir -p dist\nln -s '"+outside+"' dist/App.zip\n")
	if err := f.run(); err != ErrBuildFailed {
		t.Fatalf("err = %v, want ErrBuildFailed", err)
	}
	if _, err := os.Stat(filepath.Join(f.encrypted, "App.ipa.age")); !os.IsNotExist(err) {
		t.Error("an artifact outside the checkout was returned")
	}
}

func TestExecuteMacOSBuildScrubsTheEnvironment(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "must-not-leak")
	f := newMacOSFixture(t, "mkdir -p dist\nenv > dist/App.zip\n")
	if err := f.run(); err != nil {
		t.Fatalf("build failed: %v", err)
	}
	env := f.decrypt(t, "App.ipa.age")
	if strings.Contains(env, "must-not-leak") {
		t.Error("GITHUB_TOKEN reached the build script")
	}
	if !strings.Contains(env, "HOME="+filepath.Join(filepath.Dir(f.options.LogPath), ".build-home")) {
		t.Error("build script did not get the isolated HOME")
	}
}
