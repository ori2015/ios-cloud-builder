package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// hostSimulatorCaches is where CoreSimulator builds system library caches on the Mac; a var for tests.
var hostSimulatorCaches = "/Library/Developer/CoreSimulator/Caches/dyld"

// ensureSimulatorCache builds the system library cache of the simulator's iOS when this Mac has none. Without
// it every simulator process loads its own copy of the system libraries, which costs about ten times the memory
// (https://github.com/MobAI-App/simslim/issues/46). Only a speed-up: a problem is logged and the run goes on.
func ensureSimulatorCache(run executor, dir string, sim simulatorChoice) {
	runtimeID := "com.apple.CoreSimulator.SimRuntime.iOS-" + strings.ReplaceAll(sim.Runtime, ".", "-")
	list, err := run.capture(dir, "xcrun", "simctl", "list", "runtimes", "-j")
	if err != nil {
		return
	}
	cached, err := simulatorCacheExists(list, runtimeID)
	fmt.Fprintf(run.log, "\nSystem library cache for iOS %s on this Mac: found=%v err=%v\n", sim.Runtime, cached, err)
	if err != nil || cached {
		return
	}
	_ = run.run(dir, "xcrun", "simctl", "runtime", "dyld_shared_cache", "update", runtimeID)
}

// simulatorCacheExists looks inside the runtime, where newer ones bring their cache, and in the Mac's own folder.
func simulatorCacheExists(listJSON []byte, runtimeID string) (bool, error) {
	var parsed struct {
		Runtimes []struct {
			Identifier  string `json:"identifier"`
			RuntimeRoot string `json:"runtimeRoot"`
			Build       string `json:"buildversion"`
			IsAvailable bool   `json:"isAvailable"`
		} `json:"runtimes"`
	}
	if err := json.Unmarshal(listJSON, &parsed); err != nil {
		return false, fmt.Errorf("parse simulator runtimes: %w", err)
	}
	known := false
	for _, runtime := range parsed.Runtimes {
		if runtime.Identifier != runtimeID || !runtime.IsAvailable || runtime.RuntimeRoot == "" || runtime.Build == "" {
			continue
		}
		if _, err := os.Stat(runtime.RuntimeRoot); err != nil {
			return false, fmt.Errorf("read the simulator runtime: %w", err)
		}
		known = true
		// The Mac's folder has one level per macOS build.
		for _, pattern := range []string{
			filepath.Join(runtime.RuntimeRoot, "System/Library/Caches/com.apple.dyld", "dyld_sim_shared_cache_*"),
			filepath.Join(hostSimulatorCaches, "*", runtimeID+"."+runtime.Build, "dyld_sim_shared_cache_*"),
		} {
			if found, _ := filepath.Glob(pattern); len(found) > 0 {
				return true, nil
			}
		}
	}
	if !known {
		return false, fmt.Errorf("no installed runtime %s", runtimeID)
	}
	return false, nil
}
