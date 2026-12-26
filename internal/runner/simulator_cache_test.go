package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSimulatorCacheExists(t *testing.T) {
	old := hostSimulatorCaches
	hostSimulatorCaches = t.TempDir()
	t.Cleanup(func() { hostSimulatorCaches = old })
	const id = "com.apple.CoreSimulator.SimRuntime.iOS-27-2"
	root := t.TempDir()
	list := []byte(fmt.Sprintf(`{"runtimes":[{"identifier":%q,"runtimeRoot":%q,"buildversion":"24C1","isAvailable":true}]}`, id, root))

	if found, err := simulatorCacheExists(list, id); err != nil || found {
		t.Fatalf("empty: found=%v err=%v", found, err)
	}
	if _, err := simulatorCacheExists(list, id+"-other"); err == nil {
		t.Fatal("an unknown runtime must be an error, not a missing cache")
	}
	for _, dir := range []string{
		filepath.Join(hostSimulatorCaches, "26C1", id+".24C1"),
		filepath.Join(root, "System/Library/Caches/com.apple.dyld"),
	} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "dyld_sim_shared_cache_arm64")
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if found, err := simulatorCacheExists(list, id); err != nil || !found {
			t.Fatalf("%s: found=%v err=%v", dir, found, err)
		}
		_ = os.Remove(file)
	}
}
