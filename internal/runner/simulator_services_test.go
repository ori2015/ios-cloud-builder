package runner

import (
	"bytes"
	"context"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSlimSimulatorWritesTheListOnce(t *testing.T) {
	old := simulatorServicesRoot
	simulatorServicesRoot = t.TempDir()
	t.Cleanup(func() { simulatorServicesRoot = old })
	const udid = "05C22DCA-6EC8-42A1-8643-809849D2E8EC"
	var log bytes.Buffer
	run := executor{ctx: context.Background(), log: &log}

	slimSimulator(run, udid, true)
	path := filepath.Join(simulatorServicesRoot, "com.apple.CoreSimulator.SimDevice."+udid, "disabled.plist")
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := xml.Unmarshal(first, new(struct{})); err != nil {
		t.Fatalf("not XML: %v", err)
	}
	if strings.Contains(string(first), "chronod") || !strings.Contains(string(first), "<key>com.apple.newsd</key>\n\t<true/>") {
		t.Fatalf("list = %s", first)
	}
	// A list that is already there belongs to someone else.
	slimSimulator(run, udid, false)
	if second, _ := os.ReadFile(path); !bytes.Equal(first, second) {
		t.Fatal("an existing list was replaced")
	}
	slimSimulator(run, "../../etc", false)
	if !strings.Contains(log.String(), "unexpected simulator identifier") {
		t.Fatalf("log = %s", log.String())
	}
}

// Services an app can call must stay on, or a run would show failures the app does not have.
func TestSlimSimulatorKeepsWhatAppsCall(t *testing.T) {
	needed := map[string]bool{}
	for _, name := range []string{"cloudd", "akd", "apsd", "storekitd", "assetsd", "contactsd", "calaccessd", "remindd", "healthd", "homed",
		"weatherd", "navd", "searchd", "corespotlightservice", "liveactivitiesd", "linkd", "swcd", "passd", "mobileassetd", "sharingd", //nolint:misspell // service names
		"MapKit.SnapshotService", "mediaanalysisd.service", "devicecheckd", "gamed", "assistantd", "corespeechd", "modelmanagerd"} {
		needed["com.apple."+name] = true
	}
	for _, service := range append(append([]string{}, unusedSimulatorServices...), widgetSimulatorServices...) {
		if needed[service] {
			t.Errorf("%s must stay on", service)
		}
	}
}

func TestHasAppExtensions(t *testing.T) {
	app := filepath.Join(t.TempDir(), "App.app")
	if err := os.MkdirAll(filepath.Join(app, "PlugIns", "AppTests.xctest"), 0700); err != nil {
		t.Fatal(err)
	}
	if hasAppExtensions(app) {
		t.Error("a test bundle is not an extension")
	}
	if err := os.Mkdir(filepath.Join(app, "PlugIns", "Widget.appex"), 0700); err != nil {
		t.Fatal(err)
	}
	if !hasAppExtensions(app) {
		t.Error("the app's widget was missed")
	}
}

func TestUsesFaceID(t *testing.T) {
	app := t.TempDir()
	write := func(keys string) {
		body := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>` + keys + `</dict></plist>`
		if err := os.WriteFile(filepath.Join(app, "Info.plist"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !usesFaceID(app) {
		t.Error("an unreadable app must keep the Face ID answers")
	}
	write("<key>CFBundleIdentifier</key><string>a.b</string>")
	if usesFaceID(app) {
		t.Error("an app without the text cannot ask for Face ID")
	}
	write("<key>NSFaceIDUsageDescription</key><string>Unlock</string>")
	if !usesFaceID(app) {
		t.Error("the Face ID text was missed")
	}
}
