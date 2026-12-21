// Package runner implements the small trusted helper used by the public
// central-builder workflow. It deliberately accepts structured iOS build
// options rather than commands or scripts.
package runner

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"filippo.io/age"
	"github.com/MobAI-App/ios-builder/internal/projectdetect"
	"github.com/MobAI-App/ios-builder/internal/registry"
)

const (
	FrameworkAuto         = "auto"
	FrameworkNative       = projectdetect.FrameworkNative
	FrameworkFlutter      = projectdetect.FrameworkFlutter
	FrameworkReactNative  = projectdetect.FrameworkReactNative
	FrameworkExpo         = projectdetect.FrameworkExpo
	FrameworkKMP          = projectdetect.FrameworkKMP
	FrameworkCordova      = projectdetect.FrameworkCordova
	FrameworkIonic        = projectdetect.FrameworkIonic
	FrameworkTauri        = projectdetect.FrameworkTauri
	FrameworkNativeScript = projectdetect.FrameworkNativeScript
	FrameworkSparkling    = projectdetect.FrameworkSparkling
	FrameworkMAUI         = projectdetect.FrameworkMAUI
	FrameworkGodot        = projectdetect.FrameworkGodot
)

// Operations accepted from workflow_dispatch. Only OperationBuild leaves the
// application unsigned; the other two sign in the protected Apple environment
// and differ in where the signed application goes.
const (
	OperationBuild      = "build"
	OperationTestFlight = "testflight"
	OperationAdHoc      = "adhoc"
	// OperationTest builds for the iOS Simulator and runs the project's unit tests.
	// It is unsigned, produces no IPA and returns only the encrypted log.
	OperationTest = "test"
	// OperationScreenshots builds for the iOS Simulator and runs the project's
	// Maestro screenshot flow. It is unsigned and returns the PNGs encrypted.
	OperationScreenshots = "screenshots"
	// OperationMacOS builds a registered native macOS application by running
	// its registered build script, and returns the one file it produces,
	// encrypted to the caller. It is unsigned and needs no Apple credentials.
	OperationMacOS = "macos"
)

var (
	buildIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	schemePattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._+()-]{0,127}$`)
)

// Inputs are the complete set of values accepted from workflow_dispatch.
type Inputs struct {
	BuildID           string
	ProjectID         string
	ArtifactRecipient string
	Operation         string
}

// Validate rejects values that could widen repository access, escape the
// source checkout, or turn the workflow into a generic command runner.
func (in *Inputs) Validate() error {
	if !buildIDPattern.MatchString(in.BuildID) || in.BuildID == "." || in.BuildID == ".." {
		return fmt.Errorf("invalid build_id")
	}
	if !registry.ProjectIDPattern.MatchString(in.ProjectID) {
		return fmt.Errorf("invalid project_id")
	}
	recipient, err := age.ParseX25519Recipient(in.ArtifactRecipient)
	if err != nil || recipient.String() != in.ArtifactRecipient {
		return fmt.Errorf("invalid artifact_recipient")
	}
	if in.Operation != OperationBuild && in.Operation != OperationTest && in.Operation != OperationScreenshots && in.Operation != OperationTestFlight && in.Operation != OperationAdHoc && in.Operation != OperationMacOS && in.Operation != OperationFeedback {
		return fmt.Errorf("invalid operation")
	}
	return nil
}

// ResolveProject validates the secret registry, emits masks before returning
// any private metadata, and appends trusted values to the GitHub output file.
func ResolveProject(in *Inputs, registryJSON, outputPath string, commands io.Writer) error {
	if err := in.Validate(); err != nil {
		return err
	}
	value, err := registry.Parse([]byte(registryJSON))
	if err != nil {
		return fmt.Errorf("protected project registry is invalid")
	}
	project, err := value.Resolve(in.ProjectID)
	if err != nil {
		return fmt.Errorf("opaque project is not authorized")
	}
	snapshotRef := "refs/ios-builder/jobs/" + project.SnapshotNamespace + "/" + in.BuildID
	for _, value := range registry.MaskValues(&project, snapshotRef) {
		if _, err := fmt.Fprintf(commands, "::add-mask::%s\n", value); err != nil {
			return fmt.Errorf("register private metadata masks")
		}
	}
	if !filepath.IsAbs(outputPath) {
		return fmt.Errorf("invalid GitHub output path")
	}
	output, err := os.OpenFile(outputPath, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return fmt.Errorf("open GitHub output")
	}
	defer output.Close()
	if in.Operation == OperationFeedback {
		// Feedback is read from App Store Connect for the pinned application
		// only; no source is checked out and nothing is built.
		if project.BundleID == "" {
			return fmt.Errorf("feedback requires a pinned bundle identifier; re-register the project to record it")
		}
	} else if project.IsMacOS() != (in.Operation == OperationMacOS) {
		if project.IsMacOS() {
			return fmt.Errorf("this project is registered as a macOS application; use the macos operation")
		}
		return fmt.Errorf("the macos operation requires a project registered with a macOS build script")
	}
	configuration := project.Configuration
	signed := in.Operation == OperationTestFlight || in.Operation == OperationAdHoc
	if signed || in.Operation == OperationScreenshots {
		configuration = "Release"
	}
	// Refuse to sign a project whose application identity is not pinned. The
	// bundle identifier used at signing time is otherwise read from the built
	// application, which project code controls, so an unpinned project could be
	// signed as any other application in the same Apple team and inherit its
	// entitlements. Unsigned builds are unaffected.
	if signed && project.BundleID == "" {
		return fmt.Errorf("signed operations require a pinned bundle identifier; re-register the project to record it")
	}
	values := map[string]string{
		"source_owner": project.Owner, "source_repo": project.Repo, "snapshot_ref": snapshotRef,
		"app_path": project.AppPath, "ios_path": project.IOSPath, "scheme": project.Scheme, "configuration": configuration,
		"framework_hint": project.FrameworkHint, "bundle_id": project.BundleID,
		"macos_build_script": project.MacOSBuildScript, "macos_artifact": project.MacOSArtifact,
	}
	for _, name := range []string{"source_owner", "source_repo", "snapshot_ref", "app_path", "ios_path", "scheme", "configuration", "framework_hint", "bundle_id", "macos_build_script", "macos_artifact"} {
		if _, err := fmt.Fprintf(output, "%s=%s\n", name, values[name]); err != nil {
			return fmt.Errorf("write trusted project outputs")
		}
	}
	return output.Close()
}

func validateRelativePath(value string) error {
	if value == "" || filepath.IsAbs(value) || strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\x00\r\n") || strings.Contains(value, `\`) {
		return fmt.Errorf("must be a non-empty portable relative path")
	}
	// Registry paths are slash-separated on every platform.
	clean := path.Clean(value)
	if clean != value || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("must be clean and remain inside the checkout")
	}
	return nil
}

func validFramework(framework string) bool {
	switch framework {
	case FrameworkAuto, FrameworkNative, FrameworkFlutter, FrameworkReactNative,
		FrameworkExpo, FrameworkKMP, FrameworkCordova, FrameworkIonic, FrameworkTauri, FrameworkNativeScript, FrameworkSparkling, FrameworkMAUI, FrameworkGodot:
		return true
	default:
		return false
	}
}
