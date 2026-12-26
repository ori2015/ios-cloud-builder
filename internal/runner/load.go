package runner

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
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
		_ = run.run("/", "top", "-l", "1", "-n", "60", "-o", "mem", "-stats", "command,mem,time")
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
