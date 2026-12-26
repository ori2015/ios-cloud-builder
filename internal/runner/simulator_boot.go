package runner

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sync"
)

// simulatorBoot is a simulator that starts while the app compiles. A hosted Mac needs about two minutes
// for a first boot, which would otherwise be added after the build.
type simulatorBoot struct {
	choice  simulatorChoice
	cleanup func(run executor)

	log    bytes.Buffer // written only by the background work, read only after done
	err    error
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// startSimulator picks and boots a simulator in the background, then runs prepare on it (may be nil).
// prepare returns what must be undone when the simulator is taken into use (may be nil too).
func startSimulator(run executor, dir string, pick func([]byte) (simulatorChoice, error), prepare func(run executor, udid string) func(executor)) *simulatorBoot {
	ctx, cancel := context.WithCancel(run.ctx)
	boot := &simulatorBoot{cancel: cancel, done: make(chan struct{})}
	background := executor{ctx: ctx, env: run.env, log: &boot.log}
	go func() {
		defer close(boot.done)
		list, err := background.capture(dir, "xcrun", "simctl", "list", "devices", "available", "-j")
		if err != nil {
			boot.err = fmt.Errorf("list simulators: %w", err)
			return
		}
		if boot.choice, boot.err = pick(list); boot.err != nil {
			return
		}
		// boot fails when the simulator already runs; bootstatus -b is what tells whether it is usable.
		_ = background.run(dir, "xcrun", "simctl", "boot", boot.choice.UDID)
		if boot.err = background.run(dir, "xcrun", "simctl", "bootstatus", boot.choice.UDID, "-b"); boot.err != nil {
			return
		}
		if prepare != nil {
			boot.cleanup = prepare(background, boot.choice.UDID)
		}
	}()
	return boot
}

// wait returns the simulator once it is ready. What the background work logged is added to the private log here,
// in one piece, so it never mixes with the build's own output.
func (b *simulatorBoot) wait(run executor) (simulatorChoice, error) {
	<-b.done
	b.once.Do(func() {
		_, _ = io.Copy(run.log, &b.log)
		if b.cleanup != nil {
			b.cleanup(run)
		}
	})
	return b.choice, b.err
}

// stop ends background work that is still going on, for a run that failed before it used the simulator.
func (b *simulatorBoot) stop() {
	b.cancel()
	<-b.done
}
