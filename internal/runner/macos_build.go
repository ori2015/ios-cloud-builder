package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// MaxMacOSBuildTimeout bounds the project's macOS build script; the build job
// itself has 45 minutes.
const MaxMacOSBuildTimeout = 40 * time.Minute

// maxMacOSArtifactSize matches the IPA limit the CLI enforces on download.
const maxMacOSArtifactSize = int64(1024 * 1024 * 1024)

// MacOSBuildOptions are the inputs of a native macOS build. There is no fixed
// macOS build pipeline: the project's registered script builds the
// application, and the single file it leaves at Artifact is returned.
type MacOSBuildOptions struct {
	SourceRoot   string        // absolute private checkout; the script's working directory
	Script       string        // registered build script, relative to SourceRoot
	Artifact     string        // registered output file, relative to SourceRoot
	LogPath      string        // <private-output>/build.log
	ArtifactPath string        // <private-output>/App.ipa, the shared transport slot
	Timeout      time.Duration // limit for the script
}

func (options *MacOSBuildOptions) validate() error {
	if options == nil {
		return fmt.Errorf("missing macOS build options")
	}
	if !validCheckoutFile(options.Script) || !validCheckoutFile(options.Artifact) {
		return fmt.Errorf("invalid macOS build script or artifact path")
	}
	if options.Timeout <= 0 || options.Timeout > MaxMacOSBuildTimeout {
		return fmt.Errorf("invalid macOS build timeout")
	}
	for _, path := range []string{options.SourceRoot, options.LogPath, options.ArtifactPath} {
		if path == "" || !filepath.IsAbs(path) {
			return fmt.Errorf("runner paths must be absolute")
		}
	}
	if filepath.Base(options.LogPath) != "build.log" || filepath.Base(options.ArtifactPath) != "App.ipa" ||
		filepath.Dir(options.LogPath) != filepath.Dir(options.ArtifactPath) ||
		filepath.Base(filepath.Dir(options.LogPath)) != "private-output" ||
		pathWithin(options.SourceRoot, filepath.Dir(options.LogPath)) {
		return fmt.Errorf("invalid private output paths")
	}
	return nil
}

// validCheckoutFile accepts a clean relative path to a file outside .git.
func validCheckoutFile(value string) bool {
	if len(value) > 256 || validateRelativePath(value) != nil || value == "." {
		return false
	}
	first, _, _ := strings.Cut(value, "/")
	return !strings.EqualFold(first, ".git") && !strings.HasPrefix(value, "-")
}

// ExecuteMacOSBuildSecure runs the project's macOS build script, then
// encrypts the private log and the file the script produced to the caller.
// The artifact travels in the App.ipa.age slot, as screenshot archives do.
func ExecuteMacOSBuildSecure(ctx context.Context, options *MacOSBuildOptions, recipient, encryptedDir string) error {
	if err := options.validate(); err != nil {
		return err
	}
	if !filepath.IsAbs(encryptedDir) || filepath.Base(encryptedDir) != "encrypted" ||
		filepath.Dir(encryptedDir) != filepath.Dir(filepath.Dir(options.LogPath)) {
		return fmt.Errorf("invalid encrypted output directory")
	}
	buildErr := buildMacOS(ctx, options)
	if _, err := os.Lstat(options.LogPath); os.IsNotExist(err) {
		_ = os.MkdirAll(filepath.Dir(options.LogPath), 0700)
		message := []byte("The macOS build could not start. No public diagnostic details were emitted.\n")
		_ = os.WriteFile(options.LogPath, message, 0600)
	}
	if buildErr != nil {
		// A failed build returns its log only, never a half-built artifact.
		_ = os.Remove(options.ArtifactPath)
	}
	if err := EncryptArtifacts(recipient, options.LogPath, options.ArtifactPath, encryptedDir); err != nil {
		return fmt.Errorf("encrypt private build artifacts")
	}
	if buildErr != nil {
		return ErrBuildFailed
	}
	return nil
}

func buildMacOS(ctx context.Context, options *MacOSBuildOptions) error {
	if err := os.MkdirAll(filepath.Dir(options.LogPath), 0700); err != nil {
		return fmt.Errorf("prepare private output")
	}
	logFile, err := os.OpenFile(options.LogPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("prepare private build log")
	}
	defer logFile.Close()
	if err := runMacOSScript(ctx, options, logFile); err != nil {
		fmt.Fprintf(logFile, "\nBuild failed: %v\n", err)
		return ErrBuildFailed
	}
	if err := logFile.Sync(); err != nil {
		return ErrBuildFailed
	}
	return nil
}

func runMacOSScript(ctx context.Context, options *MacOSBuildOptions, privateLog *os.File) error {
	sourceRoot, err := filepath.EvalSymlinks(options.SourceRoot)
	if err != nil {
		return fmt.Errorf("resolve source checkout: %w", err)
	}
	if err := VerifyCheckoutNoCredentials(sourceRoot); err != nil {
		return err
	}
	if _, err := resolveCheckoutFile(sourceRoot, options.Script); err != nil {
		return fmt.Errorf("build script: %w", err)
	}
	privateHome := filepath.Join(filepath.Dir(options.LogPath), ".build-home")
	_ = os.RemoveAll(privateHome)
	if err := os.Mkdir(privateHome, 0700); err != nil {
		return fmt.Errorf("create isolated build home: %w", err)
	}
	defer func() { _ = os.RemoveAll(privateHome) }()

	scriptCtx, cancel := context.WithTimeout(ctx, options.Timeout)
	defer cancel()
	// The script path is validated above and passed after "--", so bash never
	// reads it as an option.
	cmd := exec.CommandContext(scriptCtx, "/bin/bash", "--", options.Script)
	cmd.Dir = sourceRoot
	// The same allowlisted environment and isolated HOME as an iOS build, so
	// no Actions runtime or credential value reaches the project's script.
	cmd.Env = ChildEnvironment(sourceRoot, privateHome)
	cmd.Stdout = privateLog
	cmd.Stderr = privateLog
	cmd.WaitDelay = 10 * time.Second
	fmt.Fprintf(privateLog, "$ bash -- %s\n(working directory %s, timeout %s)\n\n", options.Script, sourceRoot, options.Timeout)
	runErr := cmd.Run()
	switch {
	case errors.Is(scriptCtx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("build script timed out after %s", options.Timeout)
	case runErr != nil:
		return fmt.Errorf("build script failed: %w", runErr)
	}

	artifact, err := resolveCheckoutFile(sourceRoot, options.Artifact)
	if err != nil {
		return fmt.Errorf("build artifact %s: %w", options.Artifact, err)
	}
	return copyRegularFile(artifact, options.ArtifactPath, maxMacOSArtifactSize)
}

// resolveCheckoutFile proves that relative, once every symlink is resolved,
// names a non-empty regular file inside root and outside its Git metadata.
func resolveCheckoutFile(root, relative string) (string, error) {
	if !validCheckoutFile(relative) {
		return "", fmt.Errorf("invalid path")
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(relative)))
	if err != nil {
		return "", fmt.Errorf("does not exist")
	}
	inside, err := filepath.Rel(root, resolved)
	if err != nil || !pathWithin(root, resolved) {
		return "", fmt.Errorf("resolves outside the checkout")
	}
	if first, _, _ := strings.Cut(filepath.ToSlash(inside), "/"); strings.EqualFold(first, ".git") {
		return "", fmt.Errorf("resolves into Git metadata")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", fmt.Errorf("is not a non-empty regular file")
	}
	return resolved, nil
}

func copyRegularFile(source, destination string, limit int64) error {
	input, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("open build artifact")
	}
	defer input.Close()
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("stage build artifact")
	}
	written, copyErr := io.Copy(output, io.LimitReader(input, limit+1))
	closeErr := output.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(destination)
		return fmt.Errorf("stage build artifact")
	}
	if written > limit {
		_ = os.Remove(destination)
		return fmt.Errorf("build artifact exceeds %d bytes", limit)
	}
	return nil
}
