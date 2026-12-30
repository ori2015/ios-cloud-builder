package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPickScreenshotSimulatorPrefersNewestProMax(t *testing.T) {
	list := []byte(`{"devices":{
	 "com.apple.CoreSimulator.SimRuntime.iOS-18-6":[{"udid":"A","name":"iPhone 16 Pro Max","isAvailable":true}],
	 "com.apple.CoreSimulator.SimRuntime.iOS-26-2":[
	  {"udid":"B","name":"iPhone 17","isAvailable":true},
	  {"udid":"C","name":"iPhone 16 Pro Max","isAvailable":true},
	  {"udid":"D","name":"iPhone 17 Pro Max","isAvailable":true},
	  {"udid":"E","name":"iPhone 18 Pro Max","isAvailable":false}]}}`)
	got, err := pickScreenshotSimulator(list, "iphone")
	if err != nil || got.UDID != "D" || got.Runtime != "26.2" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestPickScreenshotSimulatorFallsBackToAnyIPhone(t *testing.T) {
	list := []byte(`{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-26-0":[{"udid":"B","name":"iPhone 17","isAvailable":true}]}}`)
	got, err := pickScreenshotSimulator(list, "iphone")
	if err != nil || got.UDID != "B" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestScreenshotFlowPrefersAppRootAndStaysInCheckout(t *testing.T) {
	source := t.TempDir()
	app := filepath.Join(source, "app")
	for _, dir := range []string{filepath.Join(app, ".maestro"), filepath.Join(source, ".maestro")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "screenshots.yaml"), []byte("appId: x\n---\n- launchApp\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	source, _ = filepath.EvalSymlinks(source)
	got, err := screenshotFlow(source, filepath.Join(source, "app"))
	if err != nil || got != filepath.Join(source, "app", ".maestro", "screenshots.yaml") {
		t.Fatalf("got %q, %v", got, err)
	}
	outside := t.TempDir()
	_ = os.WriteFile(filepath.Join(outside, "flow.yaml"), []byte("x"), 0600)
	_ = os.Remove(filepath.Join(source, "app", ".maestro", "screenshots.yaml"))
	_ = os.Symlink(filepath.Join(outside, "flow.yaml"), filepath.Join(source, "app", ".maestro", "screenshots.yaml"))
	if _, err := screenshotFlow(source, filepath.Join(source, "app")); err == nil {
		t.Fatal("a flow outside the checkout was accepted")
	}
}

func TestScreenshotFlowMissing(t *testing.T) {
	source := t.TempDir()
	if _, err := screenshotFlow(source, source); err == nil {
		t.Fatal("missing flow accepted")
	}
}

func TestCollectFlowScreenshotsSkipsMaestroDebugImages(t *testing.T) {
	shots := t.TempDir()
	write := func(rel string) {
		path := filepath.Join(shots, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("png"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("maestro-output/takeScreenshot/02_map.png")
	write("maestro-output/takeScreenshot/01_home.png")
	write("maestro-output/screenshots/screenshot-step-3.png")
	write("maestro-output/commands.json")
	write("legacy.png")
	got := collectFlowScreenshots(shots)
	var names []string
	for _, p := range got {
		names = append(names, filepath.Base(p))
	}
	if len(names) != 3 || names[0] != "legacy.png" || names[1] != "01_home.png" || names[2] != "02_map.png" {
		t.Fatalf("got %v", names)
	}
}

func TestScreenshotMediaListsOnlyMediaInsideCheckout(t *testing.T) {
	source := t.TempDir()
	source, _ = filepath.EvalSymlinks(source)
	media := filepath.Join(source, ".maestro", "media")
	if err := os.MkdirAll(media, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"b.jpg", "a.PNG", "notes.txt", "clip.mov"} {
		_ = os.WriteFile(filepath.Join(media, name), []byte("x"), 0600)
	}
	flow := filepath.Join(source, ".maestro", "screenshots.yaml")
	got, err := screenshotMedia(source, flow)
	if err != nil || len(got) != 3 || filepath.Base(got[0]) != "a.PNG" {
		t.Fatalf("got %v, %v", got, err)
	}
	outside := filepath.Join(t.TempDir(), "x.jpg")
	_ = os.WriteFile(outside, []byte("x"), 0600)
	_ = os.Symlink(outside, filepath.Join(media, "z.jpg"))
	if _, err := screenshotMedia(source, flow); err == nil {
		t.Fatal("media outside the checkout accepted")
	}
}

func TestScreenshotMediaMissingDirectoryIsFine(t *testing.T) {
	source := t.TempDir()
	got, err := screenshotMedia(source, filepath.Join(source, ".maestro", "screenshots.yaml"))
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestCollectMaestroFailureScreenshotsKeepsNewestThree(t *testing.T) {
	shots := t.TempDir()
	for _, rel := range []string{
		"maestro-output/screenshots/screenshot-1.png", "maestro-output/screenshots/screenshot-2.png",
		"maestro-output/screenshots/screenshot-3.png", "maestro-output/screenshots/screenshot-4.png",
		"maestro-output/takeScreenshot/01_home.png",
	} {
		path := filepath.Join(shots, rel)
		_ = os.MkdirAll(filepath.Dir(path), 0700)
		_ = os.WriteFile(path, []byte("png"), 0600)
	}
	got := collectMaestroFailureScreenshots(shots)
	if len(got) != 3 || filepath.Base(got[0]) != "screenshot-2.png" || filepath.Base(got[2]) != "screenshot-4.png" {
		t.Fatalf("got %v", got)
	}
}

func TestResolvedSimulatorEntitlementsFillsSigningVariables(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "App.entitlements")
	_ = os.WriteFile(source, []byte(`<plist><dict><key>keychain-access-groups</key><array><string>$(AppIdentifierPrefix)$(PRODUCT_BUNDLE_IDENTIFIER)</string></array><key>com.apple.developer.icloud-container-identifiers</key><array><string>iCloud.com.example.app</string></array></dict></plist>`), 0600)
	out, err := resolvedSimulatorEntitlements(source, "com.example.app", dir)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(out)
	if !strings.Contains(string(data), "<string>com.example.app</string>") || strings.Contains(string(data), "$(") ||
		!strings.Contains(string(data), "iCloud.com.example.app") {
		t.Fatalf("got %s", data)
	}
}

func TestAppendCrashReportsShowsOnlyThisAppsNewReports(t *testing.T) {
	dir := t.TempDir()
	since := time.Now().Add(-time.Minute)
	_ = os.WriteFile(filepath.Join(dir, "FlowSip-2026-10-20-120000.ips"), []byte("Exception Type: EXC_CRASH\nline2"), 0600)
	_ = os.WriteFile(filepath.Join(dir, "Other-2026-10-20-120000.ips"), []byte("other app"), 0600)
	old := filepath.Join(dir, "FlowSip-2026-10-19-120000.ips")
	_ = os.WriteFile(old, []byte("old crash"), 0600)
	_ = os.Chtimes(old, since.Add(-time.Hour), since.Add(-time.Hour))
	var log strings.Builder
	appendCrashReports(&log, dir, "FlowSip", since)
	got := log.String()
	if !strings.Contains(got, "EXC_CRASH") || strings.Contains(got, "other app") || strings.Contains(got, "old crash") {
		t.Fatalf("got %q", got)
	}
}

func TestMaestroDriverStartupFailureIsRecognised(t *testing.T) {
	if !isMaestroDriverStartupFailure([]byte("iOS driver not ready in time, consider increasing timeout")) {
		t.Fatal("driver timeout not recognised")
	}
	if isMaestroDriverStartupFailure([]byte(`Assertion is false: "Recommended Route" is visible`)) {
		t.Fatal("a failed step must not be retried")
	}
}

func TestSimulatorTipsIncludeQuickPathIntroduction(t *testing.T) {
	// Regression: the "Speed up your typing by sliding your finger" sheet covered an Amiram screenshot.
	found := false
	for _, key := range simulatorTipsShown {
		found = found || key == "DidShowContinuousPathIntroduction"
	}
	if !found {
		t.Fatal("the QuickPath introduction is not suppressed")
	}
}

func TestSimulatorAppLogPredicateNamesTheApp(t *testing.T) {
	got := simulatorAppLogPredicate(`Flow"Sip`, "com.drinkordry.app")
	if !strings.Contains(got, `process == "FlowSip"`) || !strings.Contains(got, `CONTAINS[c] "com.drinkordry.app"`) || strings.Contains(got, `Flow"Sip`) ||
		!strings.Contains(got, `NOT (subsystem == "com.apple.dt.xctest")`) || !strings.Contains(got, `NOT (process BEGINSWITH "maestro-driver")`) {
		t.Fatalf("got %s", got)
	}
}

func TestLaunchedPIDReadsSimctlOutput(t *testing.T) {
	if got := launchedPID([]byte("com.drinkordry.app: 20876\nsome app output\n"), "com.drinkordry.app"); got != "20876" {
		t.Fatalf("got %q", got)
	}
	if got := launchedPID([]byte("An error was encountered processing the command\n"), "com.drinkordry.app"); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestSimulatorBuildArgsSignLocallyEmbedsEntitlements(t *testing.T) {
	// Regression: FlowSip trapped on launch because the unsigned simulator build carried no
	// CloudKit entitlement. The first attempt signs to run locally, with no team or profile.
	signed := strings.Join(simulatorBuildArgs("App.xcworkspace", "", "App", "Release", "/dd", true), " ")
	for _, want := range []string{"-workspace App.xcworkspace", "-sdk iphonesimulator", "CODE_SIGN_IDENTITY=-", "DEVELOPMENT_TEAM=", "PROVISIONING_PROFILE_SPECIFIER="} {
		if !strings.Contains(signed, want) {
			t.Fatalf("missing %q in %s", want, signed)
		}
	}
	if strings.Contains(signed, "CODE_SIGNING_ALLOWED=NO") {
		t.Fatalf("signed build disables signing: %s", signed)
	}
	unsigned := strings.Join(simulatorBuildArgs("", "App.xcodeproj", "App", "Release", "/dd", false), " ")
	if !strings.Contains(unsigned, "-project App.xcodeproj") || !strings.Contains(unsigned, "CODE_SIGNING_ALLOWED=NO") || strings.Contains(unsigned, "CODE_SIGN_IDENTITY") {
		t.Fatalf("unsigned fallback wrong: %s", unsigned)
	}
}

func TestMaestroReportedFailedStep(t *testing.T) {
	failed := []byte("Tap on \"Places\"... COMPLETED\nAssert that \"My Places\" is visible... FAILED\n")
	aborted := []byte("Tap on \"Places\"... COMPLETED\nAssert that \"My Places\" is visible...\n==== Debug output ====\n")
	if !maestroReportedFailedStep(failed) {
		t.Fatal("a failed step was not recognised")
	}
	// Regression: Maestro died mid-step in a Trip Nearby run with no failed step; that is retried.
	if maestroReportedFailedStep(aborted) {
		t.Fatal("an aborted run counted as a failed step")
	}
}

func TestMaestroAttemptStopsAtItsBudget(t *testing.T) {
	// Regression: a Trip Nearby run hung until GitHub cancelled the job, losing log and images.
	old := maestroAttemptBudget
	maestroAttemptBudget = 200 * time.Millisecond
	defer func() { maestroAttemptBudget = old }()
	var log strings.Builder
	run := executor{ctx: context.Background(), env: os.Environ(), log: &log}
	started := time.Now()
	_, err, timedOut := runMaestroAttemptWith(run, t.TempDir(), "sleep", []string{"5"})
	if err == nil || !timedOut || time.Since(started) > 3*time.Second {
		t.Fatalf("err=%v timedOut=%v after %s", err, timedOut, time.Since(started))
	}
}

func TestDriverFailureRestartsTheSimulatorBeforeRetry(t *testing.T) {
	// Regression: Stillbox's driver never started twice in the same simulator session.
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixtures are POSIX-specific")
	}
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	bin := filepath.Join(dir, "bin")
	_ = os.MkdirAll(bin, 0700)
	script := "#!/bin/sh\necho \"$(basename \"$0\") $*\" >> " + calls + "\n"
	_ = os.WriteFile(filepath.Join(bin, "xcrun"), []byte(script), 0700)
	maestro := script + "if [ ! -f " + calls + ".once ]; then touch " + calls + ".once; echo 'iOS driver not ready in time'; exit 1; fi\nexit 0\n"
	_ = os.WriteFile(filepath.Join(bin, "maestro"), []byte(maestro), 0700)
	t.Setenv("PATH", bin+":/usr/bin:/bin") // exec resolves programs from this process's PATH
	var log strings.Builder
	run := executor{ctx: context.Background(), env: []string{"PATH=" + bin + ":/usr/bin:/bin"}, log: &log}
	if err := runMaestroFlow(run, dir, "UDID", filepath.Join(dir, "out"), "flow.yaml"); err != nil {
		t.Fatalf("retry failed: %v\n%s", err, log.String())
	}
	got, _ := os.ReadFile(calls)
	order := string(got)
	shutdown := strings.Index(order, "xcrun simctl shutdown UDID")
	boot := strings.Index(order, "xcrun simctl boot UDID")
	second := strings.LastIndex(order, "maestro ")
	if shutdown < 0 || boot < shutdown || second < boot || strings.Count(order, "maestro ") != 2 {
		t.Fatalf("unexpected call order:\n%s", order)
	}
}

func TestSystemAppsToWarmCoverBothPickers(t *testing.T) {
	// Regression: Stillbox's Files and Photos pickers stayed blank / "Loading..." on a cold simulator.
	want := map[string]bool{"com.apple.DocumentsApp": false, "com.apple.mobileslideshow": false}
	for _, app := range systemAppsToWarm {
		want[app] = true
	}
	for app, ok := range want {
		if !ok {
			t.Fatalf("%s is not warmed up", app)
		}
	}
}

func TestScreenshotFlowsListsExtraFlowsInOrder(t *testing.T) {
	source, _ := filepath.EvalSymlinks(t.TempDir())
	dir := filepath.Join(source, ".maestro")
	_ = os.MkdirAll(dir, 0700)
	for _, name := range []string{"screenshots.yaml", "screenshots-tickets.yaml", "screenshots-offline.yaml", "other.yaml"} {
		_ = os.WriteFile(filepath.Join(dir, name), []byte("x"), 0600)
	}
	got, err := screenshotFlows(source, source)
	var names []string
	for _, flow := range got {
		names = append(names, flowName(flow))
	}
	if err != nil || strings.Join(names, " ") != "screenshots screenshots-offline screenshots-tickets" {
		t.Fatalf("got %v, %v", names, err)
	}
	outside := filepath.Join(t.TempDir(), "x.yaml")
	_ = os.WriteFile(outside, []byte("x"), 0600)
	_ = os.Symlink(outside, filepath.Join(dir, "screenshots-z.yaml"))
	if _, err := screenshotFlows(source, source); err == nil {
		t.Fatal("an extra flow outside the checkout was accepted")
	}
}

// fakeMaestro fails the flow named in failing and passes the others.
func fakeMaestro(t *testing.T, failing string) executor {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixtures are POSIX-specific")
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nfor last; do :; done\necho \"ran $last\"\ncase \"$last\" in *" + failing + "*) echo 'Tap on x... FAILED'; exit 1;; esac\n"
	_ = os.WriteFile(filepath.Join(bin, "maestro"), []byte(script), 0700)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	return executor{ctx: context.Background(), env: []string{"PATH=" + bin + ":/usr/bin:/bin"}, log: &strings.Builder{}}
}

func TestOneFailedFlowDoesNotStopTheOthers(t *testing.T) {
	run := fakeMaestro(t, "second")
	prepared := 0
	err := runScreenshotFlows(run, t.TempDir(), "UDID", t.TempDir(), []string{"first.yaml", "second.yaml", "third.yaml"},
		func() error { prepared++; return nil })
	log := fmt.Sprint(run.log)
	if err == nil || err.Error() != "1 of 3 flows failed" || prepared != 2 {
		t.Fatalf("err = %v, prepared = %d\n%s", err, prepared, log)
	}
	for _, want := range []string{"[flow] first: ok", "[flow] second: FAILED", "[flow] third: ok"} {
		if !strings.Contains(log, want) {
			t.Fatalf("missing %q in\n%s", want, log)
		}
	}
}

func TestFlowsAfterTheBudgetAreReportedAsNotRun(t *testing.T) {
	run := fakeMaestro(t, "none")
	old := maestroFlowsBudget
	maestroFlowsBudget = 0
	defer func() { maestroFlowsBudget = old }()
	err := runScreenshotFlows(run, t.TempDir(), "UDID", t.TempDir(), []string{"first.yaml", "second.yaml"}, func() error { return nil })
	if log := fmt.Sprint(run.log); err == nil || !strings.Contains(log, "[flow] second: FAILED (not run") {
		t.Fatalf("err = %v\n%s", err, log)
	}
}

func TestCommandsRecordTheirDuration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX program")
	}
	var log strings.Builder
	run := executor{ctx: context.Background(), env: os.Environ(), log: &log}
	if err := run.run(t.TempDir(), "sleep", "0"); err != nil || !strings.Contains(log.String(), "[time] sleep 0 took ") {
		t.Fatalf("err = %v, log = %q", err, log.String())
	}
}

func TestPickScreenshotSimulatorPicksThirteenInchIPad(t *testing.T) {
	list := []byte(`{"devices":{
	 "com.apple.CoreSimulator.SimRuntime.iOS-26-2":[
	  {"udid":"A","name":"iPhone 17 Pro Max","isAvailable":true},
	  {"udid":"B","name":"iPad Pro 11-inch (M5)","isAvailable":true},
	  {"udid":"C","name":"iPad Pro 13-inch (M5)","isAvailable":true}]}}`)
	got, err := pickScreenshotSimulator(list, "ipad")
	if err != nil || got.UDID != "C" {
		t.Fatalf("got %+v, %v", got, err)
	}
	phoneOnly := []byte(`{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-26-0":[{"udid":"A","name":"iPhone 17","isAvailable":true}]}}`)
	if got, err := pickScreenshotSimulator(phoneOnly, "ipad"); err == nil {
		t.Fatalf("picked %+v for an iPad run", got)
	}
}

func TestScreenshotDeviceFile(t *testing.T) {
	dir := t.TempDir()
	flow := filepath.Join(dir, "screenshots.yaml")
	for content, want := range map[string]string{"": "iphone", "ipad\n": "ipad", "iPhone": "iphone", "watch": ""} {
		_ = os.Remove(filepath.Join(dir, "device"))
		if content != "" {
			if err := os.WriteFile(filepath.Join(dir, "device"), []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
		}
		got, err := screenshotDevice(flow)
		if got != want || (want == "") != (err != nil) {
			t.Fatalf("%q: got %q, %v", content, got, err)
		}
	}
}
