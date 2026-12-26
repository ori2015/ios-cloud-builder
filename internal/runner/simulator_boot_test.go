package runner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeXcrun puts an xcrun on PATH that answers the simulator list and records nothing else.
func fakeXcrun(t *testing.T, script string) executor {
	t.Helper()
	if os.PathSeparator != '/' {
		t.Skip("needs a POSIX shell")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "xcrun"), []byte("#!/bin/sh\n"+script), 0700); err != nil { //nolint:gosec // test stub must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return executor{ctx: context.Background(), env: os.Environ(), log: &bytes.Buffer{}}
}

const oneSimulator = `case "$*" in *list*) echo '{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-27-2":[{"udid":"U1","name":"iPhone 18 Pro Max","isAvailable":true}]}}';; esac
`

func TestSimulatorBootsInBackground(t *testing.T) {
	run := fakeXcrun(t, oneSimulator)
	cleaned := false
	boot := startSimulator(run, t.TempDir(), pickScreenshotSimulator, func(e executor, udid string) func(executor) {
		fmt.Fprintln(e.log, "prepared", udid)
		return func(executor) { cleaned = true }
	})
	<-boot.done
	log := run.log.(*bytes.Buffer)
	if log.Len() != 0 {
		t.Fatalf("background output reached the build log early: %q", log)
	}
	sim, err := boot.wait(run)
	if err != nil || sim.UDID != "U1" || !cleaned {
		t.Fatalf("sim=%+v err=%v cleaned=%v", sim, err, cleaned)
	}
	if !strings.Contains(log.String(), "bootstatus U1 -b") || !strings.Contains(log.String(), "prepared U1") {
		t.Fatalf("log = %q", log)
	}
	boot.stop() // after use: must not block or panic
}

func TestSimulatorBootFailureIsReported(t *testing.T) {
	run := fakeXcrun(t, oneSimulator+`case "$*" in *bootstatus*) exit 3;; esac
`)
	boot := startSimulator(run, t.TempDir(), pickSimulator, func(executor, string) func(executor) {
		t.Error("prepared a simulator that did not boot")
		return nil
	})
	if sim, err := boot.wait(run); err == nil || sim.UDID != "U1" {
		t.Fatalf("sim=%+v err=%v", sim, err)
	}
}

func TestStoppingEndsARunningBoot(t *testing.T) {
	run := fakeXcrun(t, oneSimulator+`case "$*" in *bootstatus*) exec sleep 30;; esac
`)
	started := time.Now()
	boot := startSimulator(run, t.TempDir(), pickSimulator, nil)
	time.Sleep(200 * time.Millisecond)
	boot.stop()
	if time.Since(started) > 10*time.Second {
		t.Fatal("stop waited for the boot to end by itself")
	}
}
