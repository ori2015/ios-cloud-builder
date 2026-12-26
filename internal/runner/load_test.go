package runner

import "testing"

func TestLoadSummaryKeepsTheLastSample(t *testing.T) {
	sample := func(name string) string {
		return "Processes: 500 total\n2026/12/26 14:00:00\nLoad Avg: 9.1, 5.0, 2.0\nCPU usage: 90% user, 9% sys, 1% idle\nPhysMem: 6900M used\nVM: x\nDisks: 1/2G read\n\nCOMMAND   %CPU  MEM\n" + name + "   88.0  120M\n"
	}
	got := loadSummary([]byte(sample("old") + sample("mds_stores")))
	want := "Load Avg: 9.1, 5.0, 2.0 | CPU usage: 90% user, 9% sys, 1% idle | PhysMem: 6900M used | Disks: 1/2G read | mds_stores 88.0 120M"
	if got != want {
		t.Fatalf("got %q", got)
	}
	if loadSummary([]byte("top: error")) != "" {
		t.Fatal("no sample must give no line")
	}
}

func TestBusiestSimulatorApp(t *testing.T) {
	const apps = "/Users/x/Library/Developer/CoreSimulator/Devices/U/data/Containers/Bundle/Application/A/"
	ps := " 10 99.0 /usr/libexec/logd\n 11 95.0 " + apps + "maestro-driver-iosUITests-Runner.app/maestro-driver-iosUITests-Runner\n 12 80.5 " + apps + "My App.app/My App\n"
	if pid, cpu := busiestSimulatorApp([]byte(ps)); pid != 12 || cpu != 80.5 {
		t.Fatalf("pid=%d cpu=%v", pid, cpu)
	}
	if pid, _ := busiestSimulatorApp([]byte(" 12 20.0 " + apps + "App.app/App\n")); pid != 0 {
		t.Fatal("an app at rest was reported")
	}
}
