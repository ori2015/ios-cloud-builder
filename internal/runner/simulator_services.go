package runner

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// A new simulator starts around 180 background services and takes about 4 GB, on hosted Macs that have
// little more: for minutes after the boot every command there crawls. A simulator reads which services
// stay off from a file on the host, so writing it before the first boot starts it without them.
//
// Where the file lives and which services exist comes from SimSlim (https://github.com/MobAI-App/simslim,
// MIT License, Copyright (c) 2026 Interlap). The selection here is narrower. A run must show the app as it
// is, so anything an app can call stays on: iCloud, push, StoreKit, photos library, contacts, calendar,
// health, maps, weather, sign in, Spotlight (the document picker needs it), Live Activities and asset downloads.
var unusedSimulatorServices = []string{
	// Siri and on-device intelligence
	"com.apple.assistant_cdmd", "com.apple.assistant_service", "com.apple.siriinferenced", "com.apple.siriknowledged",
	"com.apple.siri.context.service", "com.apple.siri.acousticsignature", "com.apple.voicebankingd",
	"com.apple.speechmodeltrainingd", "com.apple.intelligenceplatformd", "com.apple.intelligencecontextd",
	"com.apple.intelligenceflowd", "com.apple.intelligencetasksd", "com.apple.generativeexperiencesd",
	"com.apple.knowledgeconstructiond", "com.apple.textunderstandingd", "com.apple.mlhostd", "com.apple.suggestd",
	"com.apple.parsecd", "com.apple.parsec-fbf", "com.apple.proactiveeventtrackerd", "com.apple.searchtoold",
	"com.apple.spotlightknowledged", "com.apple.spotlightknowledged.updater",
	// Background analysis of the photo library
	"com.apple.photoanalysisd", "com.apple.photosface", "com.apple.mediaanalysisd", "com.apple.mediastream.mstreamd",
	// Apple's own apps
	"com.apple.newsd", "com.apple.tipsd", "com.apple.jetpackassetd", "com.apple.gamesaved", "com.apple.email.maild",
	"com.apple.exchangesyncd", "com.apple.dataaccess.dataaccessd", "com.apple.contacts.postersyncd", "com.apple.peopled",
	"com.apple.icloudmailagent", "com.apple.icloudsubscriptionoptimizerd", "com.apple.SafariBookmarksSyncAgent",
	"com.apple.Safari.passwordbreachd", "com.apple.safarifetcherd", "com.apple.imautomatichistorydeletionagent",
	"com.apple.imcore.imtransferagent", "com.apple.imdpersistence.IMDPersistenceAgent", "com.apple.facetimemessagestored",
	"com.apple.healthappd", "com.apple.healthcontentd", "com.apple.finhealthd", "com.apple.fitcore",
	"com.apple.fitcore.session", "com.apple.fitnesscoachingd", "com.apple.fitnessintelligenced",
	"com.apple.activityawardsd", "com.apple.activitysharingd", "com.apple.askpermissiond", "com.apple.asktod",
	"com.apple.UsageTrackingAgent",
	// Other devices, device management, advertising and diagnostics
	"com.apple.rapportd", "com.apple.companiond", "com.apple.tvremoted", "com.apple.sociallayerd", "com.apple.announced",
	"com.apple.remotemanagementd", "com.apple.RemoteManagementAgent", "com.apple.managedassetsd",
	"com.apple.ap.promotedcontentd", "com.apple.diagnosticd", "com.apple.diagnosticextensionsd", "com.apple.feedbackd", "com.apple.rtcreportingd",
	"com.apple.securityuploadd", "com.apple.geoanalyticsd", "com.apple.triald", "com.apple.followupd",
	"com.apple.purplebuddy.budd", "com.apple.merchantd", "com.apple.businessservicesd", "com.apple.ind",
	"com.apple.storagedatad", "com.apple.StatusKitAgent", "com.apple.managedconfiguration.passcodenagd",
}

// widgetSimulatorServices draw the wallpaper and the widgets: the largest part of a simulator's memory, and
// of no use to an app without extensions of its own.
var widgetSimulatorServices = []string{"com.apple.PosterBoard", "com.apple.chronod"}

var simulatorUDIDPattern = regexp.MustCompile(`^[0-9A-Fa-f-]{36}$`)

// simulatorServicesRoot is where launchd_sim keeps each simulator's switched-off services; a var for tests.
var simulatorServicesRoot = "/private/var/tmp"

// slimSimulator keeps the services above off from the next boot of a simulator that never ran. It is only
// a speed-up: on any problem the simulator boots with everything on, and the private log says so.
func slimSimulator(run executor, udid string, keepWidgets bool) {
	services := append([]string{}, unusedSimulatorServices...)
	if !keepWidgets {
		services = append(services, widgetSimulatorServices...)
	}
	if err := writeDisabledServices(udid, services); err != nil {
		fmt.Fprintf(run.log, "\nThe simulator starts with all its services: %v\n", err)
		return
	}
	fmt.Fprintf(run.log, "\nThe simulator starts without %d background services no app calls.\n", len(services))
}

// quietHost stops two services of the throwaway Mac itself: Spotlight indexing everything a run writes, and
// diagnosticd, which passes on every simulator log line and takes a third of a processor while a simulator
// runs (https://support.circleci.com/en/articles/15090412). Reading the stored logs works without it.
func quietHost(run executor, dir string) {
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		return // someone's own Mac
	}
	_ = run.run(dir, "sudo", "-n", "mdutil", "-a", "-i", "off")
	_ = run.run(dir, "sudo", "-n", "launchctl", "unload", "-w", "/System/Library/LaunchDaemons/com.apple.diagnosticd.plist")
}

// hasAppExtensions reports whether the app brings a widget or another extension of its own. A test build
// keeps its test bundle in the same folder, which does not count.
func hasAppExtensions(appPath string) bool {
	for _, dir := range []string{"PlugIns", "Extensions"} {
		if found, _ := filepath.Glob(filepath.Join(appPath, dir, "*.appex")); len(found) > 0 {
			return true
		}
	}
	return false
}

func writeDisabledServices(udid string, services []string) error {
	if !simulatorUDIDPattern.MatchString(udid) {
		return fmt.Errorf("unexpected simulator identifier")
	}
	dir := filepath.Join(simulatorServicesRoot, "com.apple.CoreSimulator.SimDevice."+udid)
	path := filepath.Join(dir, "disabled.plist")
	if exists(path) {
		return fmt.Errorf("it already has its own list of services")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create its service list: %w", err)
	}
	sorted := append([]string{}, services...)
	sort.Strings(sorted)
	var plist strings.Builder
	plist.WriteString(xml.Header + `<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n<plist version=\"1.0\">\n<dict>\n")
	for _, service := range sorted {
		plist.WriteString("\t<key>" + service + "</key>\n\t<true/>\n")
	}
	plist.WriteString("</dict>\n</plist>\n")
	if err := os.WriteFile(path, []byte(plist.String()), 0644); err != nil { //nolint:gosec // launchd_sim's own mode for this file
		return fmt.Errorf("write its service list: %w", err)
	}
	return nil
}
