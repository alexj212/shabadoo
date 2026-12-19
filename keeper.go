package main

// keeper.go — on a Mac, the process the claude tmux server belongs to.
//
// macOS Local Network privacy decides whether a session may reach the LAN by
// looking up the process that STARTED its tmux server, and that lookup only
// works while the process is alive ("Failed to get the signing identifier for
// <pid>: No such process", then blocked). launchd agents are not exempt
// (Apple TN3179). Every other starter exits within seconds: `boot` is a
// one-shot, `win open` returns, and the node agent is replaced by every
// upgrade. A cached allow outlives the starter (measured: 3+ minutes after it
// was killed), but nehelper looks again when its cache changes, and a laptop
// that sleeps and changes networks gives it plenty of reasons. Measured on the
// mac 2026-12-19: a server whose first lookup came after its starter died stayed
// blocked for five weeks.
//
// So the keeper is a launchd job that starts the tmux server and then stays
// alive, doing nothing else. It is never restarted by `upgrade` (only the node
// agent is), and `setup --service` leaves it running when its plist is
// unchanged. Keeping it trivially simple is the point: if it dies, the server
// it started keeps running but loses its attribution.
//
// It starts an EMPTY server (exit-empty off) rather than a session, so the
// first window is still created by `launch` with its usual name, directory and
// environment; only the server's parentage changes.

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const keeperLabel = "dev.shabadoo.tmux"

// keeperWait bounds how long launch waits for the keeper to bring a server up
// before starting one itself.
const keeperWait = 6 * time.Second

func keeperPidPath() string { return filepath.Join(defaultStateDir(), "keeper.pid") }

// tmuxServerRunning reports whether a tmux server answers on the default
// socket. show-options needs a running server but, unlike new-session or
// start-server, never starts one, so asking cannot change the answer.
func tmuxServerRunning(ctx context.Context) bool {
	return exec.CommandContext(ctx, "tmux", "show-options", "-g", "exit-empty").Run() == nil
}

// startKeptServer starts a tmux server with no sessions that stays up when it
// has none. Run as this process's child, so the server is attributed to it.
func startKeptServer(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "tmux",
		"start-server", ";", "set-option", "-g", "exit-empty", "off").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// keeperAlive reports whether the pid in the keeper's pid file is a live
// process. Any doubt (no file, garbage, a dead pid) reads as not alive, so
// launch falls back to starting the server itself, which is the old behaviour.
func keeperAlive() bool {
	b, err := os.ReadFile(keeperPidPath())
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

// waitForKeeper gives a running keeper the chance to start the tmux server, so
// the server belongs to the keeper and not to whichever short-lived command
// happened to need it first. No keeper (every linux host, a mac without the
// job): returns at once.
func waitForKeeper(ctx context.Context) {
	if !keeperAlive() || tmuxServerRunning(ctx) {
		return
	}
	deadline := time.Now().Add(keeperWait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
		if tmuxServerRunning(ctx) {
			return
		}
	}
	fmt.Fprintf(os.Stderr, "keeper is running but did not start the tmux server within %s; "+
		"starting it here, so on macOS its sessions may be refused LAN access\n", keeperWait)
}

func runKeeper(args []string) {
	fset := flag.NewFlagSet("keeper", flag.ExitOnError)
	every := fset.Duration("every", 2*time.Second, "how often to check that the tmux server is up")
	fset.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	pid := os.Getpid()
	if err := os.MkdirAll(filepath.Dir(keeperPidPath()), 0o700); err == nil {
		if err := os.WriteFile(keeperPidPath(), []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
			log.Printf("keeper: cannot write %s: %v; launch will not wait for this keeper", keeperPidPath(), err)
		}
	}
	defer func() {
		// Only remove the file if it is still ours: a newer keeper may own it.
		if b, err := os.ReadFile(keeperPidPath()); err == nil && strings.TrimSpace(string(b)) == strconv.Itoa(pid) {
			os.Remove(keeperPidPath())
		}
	}()

	if tmuxServerRunning(ctx) {
		log.Printf("keeper %d: a tmux server is already running, started by something else. "+
			"Its sessions keep that starter's Local Network attribution; restart the server once "+
			"(tmux kill-server) and this keeper will start the new one", pid)
	} else {
		log.Printf("keeper %d: starting", pid)
	}

	tick := time.NewTicker(*every)
	defer tick.Stop()
	for {
		if !tmuxServerRunning(ctx) {
			if err := startKeptServer(ctx); err != nil {
				log.Printf("keeper %d: start tmux server: %v", pid, err)
			} else {
				log.Printf("keeper %d: started the tmux server", pid)
			}
		}
		select {
		case <-ctx.Done():
			log.Printf("keeper %d: stopping", pid)
			return
		case <-tick.C:
		}
	}
}

// keeperNeedsReload decides whether setup should restart the keeper job.
// Restarting it orphans the running tmux server (its starter is gone), so an
// unchanged plist on a loaded job is left alone.
func keeperNeedsReload(old, plist []byte, loaded bool) bool {
	return !loaded || string(old) != string(plist)
}
