package runner

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// loadSampleEvery is how often a simulator run notes what keeps its Mac busy.
const loadSampleEvery = 30 * time.Second

// recordLoad samples the busiest processes until the returned function is called, which writes the samples
// to the private log. A hosted Mac is small, and a freshly booted simulator can slow every command on it:
// the command timings show that a step was slow, these lines show why.
func recordLoad(run executor) (stop func()) {
	ctx, cancel := context.WithCancel(run.ctx)
	var samples bytes.Buffer
	stuck := stuckAppFinder{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			// The first of two samples has no CPU figures yet; only the second is kept.
			cmd := exec.CommandContext(ctx, "top", "-l", "2", "-s", "1", "-n", "6", "-o", "cpu", "-stats", "command,cpu,mem")
			cmd.Env = run.env
			if output, err := cmd.Output(); err == nil {
				if line := loadSummary(output); line != "" {
					fmt.Fprintf(&samples, "[load] %s %s\n", time.Now().UTC().Format("15:04:05"), line)
				}
			}
			stuck.look(ctx, run.env, &samples)
			select {
			case <-ctx.Done():
				return
			case <-time.After(loadSampleEvery):
			}
		}
	}()
	return func() {
		cancel()
		<-done
		_, _ = fmt.Fprintf(run.log, "\n%s", samples.Bytes())
	}
}

// loadSummary turns the last sample of top's output into one line: load average, CPU, memory and processes.
func loadSummary(output []byte) string {
	start := bytes.LastIndex(output, []byte("Processes:"))
	if start < 0 {
		return ""
	}
	var parts [][]byte
	table := false
	for _, line := range bytes.Split(output[start:], []byte("\n")) {
		line = bytes.Join(bytes.Fields(line), []byte(" "))
		switch {
		case len(line) == 0:
		case bytes.HasPrefix(line, []byte("COMMAND")):
			table = true
		case table, bytes.HasPrefix(line, []byte("Load Avg")), bytes.HasPrefix(line, []byte("CPU usage")),
			bytes.HasPrefix(line, []byte("PhysMem")), bytes.HasPrefix(line, []byte("Disks")):
			parts = append(parts, line)
		}
	}
	return string(bytes.Join(parts, []byte(" | ")))
}

const (
	// stuckAppCPU is far above what a screen at rest uses, also beside a busy simulator.
	stuckAppCPU       = 50.0
	maxStuckReports   = 3
	maxStuckReportLen = 200_000
)

// stuckAppFinder notices an app that keeps a processor busy through several samples in a row. An app that
// redraws without end looks right in a picture and only makes a check fail or crawl; the call stack shows why.
type stuckAppFinder struct {
	pid, streak, reports int
}

func (f *stuckAppFinder) look(ctx context.Context, env []string, log *bytes.Buffer) {
	cmd := exec.CommandContext(ctx, "ps", "-Aro", "pid=,pcpu=,comm=")
	cmd.Env = env
	output, err := cmd.Output()
	if err != nil {
		return
	}
	pid, cpu := busiestSimulatorApp(output)
	if pid == 0 || pid != f.pid {
		f.pid, f.streak = pid, 0
	}
	if pid == 0 {
		return
	}
	f.streak++
	if f.streak < 3 || f.reports >= maxStuckReports {
		return
	}
	f.streak = 0
	f.reports++
	fmt.Fprintf(log, "[stuck] the app has used a processor through three samples (now %.0f%%); its call stack:\n", cpu)
	sample := exec.CommandContext(ctx, "sample", strconv.Itoa(pid), "3", "-mayDie", "-file", "/dev/stdout")
	sample.Env = env
	stack, _ := sample.Output()
	log.Write(stack[:min(len(stack), maxStuckReportLen)])
	log.WriteString("\n[stuck] end of call stack\n")
}

// busiestSimulatorApp finds the installed simulator app (not a system one) above the threshold in ps output
// that is sorted by CPU.
func busiestSimulatorApp(ps []byte) (pid int, cpu float64) {
	for _, line := range strings.Split(string(ps), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || !strings.Contains(line, "/CoreSimulator/Devices/") ||
			!strings.Contains(line, "/data/Containers/Bundle/Application/") || strings.Contains(line, "UITests-Runner") ||
			strings.Contains(line, "maestro-driver") {
			continue
		}
		pid, _ = strconv.Atoi(fields[0])
		cpu, _ = strconv.ParseFloat(fields[1], 64)
		if cpu < stuckAppCPU {
			return 0, 0
		}
		return pid, cpu
	}
	return 0, 0
}
