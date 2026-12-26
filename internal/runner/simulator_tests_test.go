package runner

import "testing"

const simList = `{"devices":{
 "com.apple.CoreSimulator.SimRuntime.iOS-17-5":[{"udid":"A","name":"iPhone 15","isAvailable":true}],
 "com.apple.CoreSimulator.SimRuntime.iOS-26-2":[
   {"udid":"B","name":"iPad Pro","isAvailable":true},
   {"udid":"C","name":"iPhone 17","isAvailable":true},
   {"udid":"D","name":"iPhone 16e","isAvailable":false}],
 "com.apple.CoreSimulator.SimRuntime.watchOS-11-0":[{"udid":"W","name":"iPhone-like","isAvailable":true}]}}`

func TestPickSimulatorPrefersNewestRuntimeAvailableIPhone(t *testing.T) {
	got, err := pickSimulator([]byte(simList))
	if err != nil || got.UDID != "C" || got.Runtime != "26.2" {
		t.Fatalf("pickSimulator() = %#v, %v", got, err)
	}
}

func TestPickSimulatorErrors(t *testing.T) {
	if _, err := pickSimulator([]byte(`{"devices":{}}`)); err == nil {
		t.Fatal("expected error without simulators")
	}
	if _, err := pickSimulator([]byte(`nope`)); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestFilterOutDestinationKeepsContainerAndScheme(t *testing.T) {
	got := filterOutDestination([]string{"-project", "A.xcodeproj", "-scheme", "S", "-destination", "x", "-derivedDataPath", "/d", "CODE_SIGNING_ALLOWED=NO", "-showdestinations"})
	want := []string{"-project", "A.xcodeproj", "-scheme", "S", "-showdestinations"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestFilterDestinationArgs(t *testing.T) {
	got := filterDestinationArgs([]string{"-workspace", "W.xcworkspace", "-scheme", "S", "-destination", "x", "A=B"})
	if len(got) != 4 || got[0] != "-workspace" || got[3] != "S" {
		t.Fatalf("got %v", got)
	}
}

// Regression: a test host that crashed (FlowSip, CloudKit without entitlement) was reported as
// "no runnable simulator destination".
func TestTestsReachedExecution(t *testing.T) {
	ran := []string{
		"Testing started\n",
		"Testing failed:\n\tApp (1) encountered an error (Early unexpected exit)\n** TEST FAILED **",
		"Test Suite 'All tests' started at 2026-10-21",
	}
	for _, out := range ran {
		if !testsReachedExecution([]byte(out)) {
			t.Errorf("expected execution for %q", out)
		}
	}
	notRan := []string{
		"xcodebuild: error: Unable to find a destination matching the provided destination specifier",
		"error: call to main actor-isolated static method\n** TEST BUILD FAILED **",
		"",
	}
	for _, out := range notRan {
		if testsReachedExecution([]byte(out)) {
			t.Errorf("expected no execution for %q", out)
		}
	}
}

func TestSourceErrorPattern(t *testing.T) {
	if !sourceErrorPattern.MatchString("note: x\n/a/b c/View.swift:12:5: error: cannot find 'x' in scope\n") {
		t.Error("a compiler error was not recognized")
	}
	for _, other := range []string{"xcodebuild: error: Unable to find a destination", "/a/View.swift:12:5: warning: unused"} {
		if sourceErrorPattern.MatchString(other) {
			t.Errorf("%q is not a source error", other)
		}
	}
}
