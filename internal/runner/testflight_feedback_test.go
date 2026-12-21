package runner

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/MobAI-App/ios-builder/internal/registry"
)

func TestWriteTestFlightFeedbackReportsSubmissionsWithCrashLogs(t *testing.T) {
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Errorf("missing bearer token on %s", r.URL.Path)
		}
		seen = append(seen, r.URL.Path)
		switch r.URL.Path {
		case "/v1/apps":
			if r.URL.Query().Get("filter[bundleId]") != "com.example.app" {
				t.Errorf("app filter = %q", r.URL.RawQuery)
			}
			writeASCJSON(w, `{"data":[{"id":"app1","type":"apps","attributes":{"bundleId":"com.example.app"}}]}`)
		case "/v1/apps/app1/betaFeedbackCrashSubmissions":
			q := r.URL.Query()
			if q.Get("sort") != "-createdDate" || q.Get("limit") != "5" || q.Get("include") != "build" {
				t.Errorf("crash submission query = %q", r.URL.RawQuery)
			}
			writeASCJSON(w, `{"data":[
				{"id":"sub1","type":"betaFeedbackCrashSubmissions","attributes":{"createdDate":"2026-12-21T08:36:55Z","comment":"Crash","email":"t@example.com","deviceModel":"iPhone17,2","osVersion":"27.0.1","appUptimeInMilliseconds":3000,"buildBundleId":"com.example.app"},"relationships":{"build":{"data":{"type":"builds","id":"b5"}}}},
				{"id":"sub2","type":"betaFeedbackCrashSubmissions","attributes":{"comment":"again"}}],
				"included":[{"id":"b5","type":"builds","attributes":{"version":"5"}}]}`)
		case "/v1/betaFeedbackCrashSubmissions/sub1/crashLog":
			if r.URL.Query().Get("fields[betaCrashLogs]") != "logText" {
				t.Errorf("crash log query = %q", r.URL.RawQuery)
			}
			writeASCJSON(w, `{"data":{"id":"log1","type":"betaCrashLogs","attributes":{"logText":"Exception Type: EXC_BREAKPOINT\nThread 0 Crashed"}}}`)
		case "/v1/betaFeedbackCrashSubmissions/sub2/crashLog":
			w.WriteHeader(http.StatusNotFound)
			writeASCJSON(w, `{"errors":[{"title":"Not found","detail":"no log"}]}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client, _ := testASCClient(t, server.Client())
	client.baseURL = server.URL

	var out bytes.Buffer
	if err := writeTestFlightFeedback(context.Background(), client, "com.example.app", 5, &out); err != nil {
		t.Fatal(err)
	}
	report := out.String()
	for _, want := range []string{
		"2 newest submission(s)", "submission sub1", "com.example.app (build 5)", "iPhone17,2, OS 27.0.1",
		"Uptime:    3000 ms", "Comment:   Crash", "Exception Type: EXC_BREAKPOINT", "--- end of crash log ---",
		"submission sub2", "crash log unavailable: request to App Store Connect failed with HTTP 404",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report missing %q:\n%s", want, report)
		}
	}
	if len(seen) != 4 {
		t.Errorf("requests = %v", seen)
	}
}

func TestFetchTestFlightFeedbackRejectsInvalidArguments(t *testing.T) {
	for _, options := range []*FeedbackOptions{
		nil,
		{BundleID: "bad bundle", LogPath: "/tmp/x/build.log"},
		{BundleID: "com.example.app", LogPath: "relative.log"},
		{BundleID: "com.example.app", LogPath: "/tmp/x/build.log", Limit: maxFeedbackLimit + 1},
	} {
		if err := FetchTestFlightFeedback(context.Background(), options); err == nil || err == ErrFeedbackFailed {
			t.Errorf("invalid options accepted: %#v (%v)", options, err)
		}
	}
}

func TestValidateAcceptsFeedbackOperation(t *testing.T) {
	in := validInputs(t)
	in.Operation = OperationFeedback
	if err := in.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestResolveProjectFeedbackNeedsPinnedBundle(t *testing.T) {
	resolve := func(bundleID, macOSScript string) (string, error) {
		in := validInputs(t)
		in.Operation = OperationFeedback
		value := registry.New()
		project := &registry.Project{Owner: "o", Repo: "r", IOSPath: ".", Configuration: "Release", FrameworkHint: "auto",
			SnapshotNamespace: "11111111111111111111111111111111", BundleID: bundleID}
		if macOSScript != "" {
			project.MacOSBuildScript, project.MacOSArtifact = macOSScript, "dist/App.zip"
		}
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
		out, _ := os.ReadFile(outputPath)
		return string(out), err
	}
	out, err := resolve("com.example.app", "")
	if err != nil || !strings.Contains(out, "bundle_id=com.example.app\n") {
		t.Fatalf("feedback resolve = %q, %v", out, err)
	}
	if _, err := resolve("", ""); err == nil {
		t.Fatal("feedback accepted a project without a pinned bundle identifier")
	}
}

func TestFetchTestFlightFeedbackEncryptsReportWhenCredentialsMissing(t *testing.T) {
	t.Setenv("ASC_API_KEY_P8", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	options := &FeedbackOptions{BundleID: "com.example.app", LogPath: filepath.Join(dir, "private", "build.log"),
		Recipient: identity.Recipient().String(), OutputDir: filepath.Join(dir, "encrypted")}
	if err := FetchTestFlightFeedback(context.Background(), options); err != ErrFeedbackFailed {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(options.LogPath); !os.IsNotExist(err) {
		t.Fatal("plaintext report left behind")
	}
	ciphertext, err := os.Open(filepath.Join(options.OutputDir, "build.log.age"))
	if err != nil {
		t.Fatal(err)
	}
	defer ciphertext.Close()
	reader, err := age.Decrypt(ciphertext, identity)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, _ := io.ReadAll(reader)
	if !strings.Contains(string(plaintext), "App Store Connect API credentials are not configured") {
		t.Fatalf("report = %q", plaintext)
	}
}
