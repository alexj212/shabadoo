package main

// Keeping `claude remote-control` running.
//
// A session started with `--remote-control` can be CONTINUED from the Claude
// mobile app, but not created from it. Creating one needs server mode,
// `claude remote-control`, left running in a directory; without it the app
// reports the host as not connected even while every existing session is
// (measured 2026-12-26; the Remote Control docs name server mode as the way to
// start new sessions from a phone).
//
// So the agent keeps one running when CLAUDE_RC_DIR is set, the same way it
// keeps the core session: checked on every report, restarted with backoff. It
// lives in a window of the shared tmux session rather than a service of its
// own, for the Mac's sake: sessions it spawns must descend from the keeper's
// tmux server to keep Local Network access (see keeper.go).
//
// Opt-in. Phone-started sessions get whatever permission mode is configured,
// and that decision belongs to whoever owns the machine.

import (
	"context"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"time"
)

// rcKeeper restarts the remote-control server window when it is absent.
type rcKeeper struct {
	dir  string // where phone-started sessions open; empty disables the keeper
	name string // tmux window name, and the name shown in the app
	cmd  string // shell command the window runs

	attempts int
	next     time.Time

	// Seams, so this is testable without touching tmux.
	windows func(ctx context.Context) ([]string, error)
	start   func(ctx context.Context) error
	now     func() time.Time
	exists  func(dir string) bool
}

// rcWindowName is the remote-control server's window on this host.
func rcWindowName(c launchConfig) string { return "rc-" + c.HostLabel }

// rcCommand builds the server's command line.
func rcCommand(c launchConfig, mode string) string {
	parts := []string{c.Bin, "remote-control", "--name", shellQuote(rcWindowName(c))}
	if mode != "" {
		parts = append(parts, "--permission-mode", shellQuote(mode))
	}
	return strings.Join(parts, " ")
}

func newRCKeeper() *rcKeeper {
	c := loadLaunchConfig()
	file := envFileMap(claudeEnvPath())
	k := &rcKeeper{
		dir:     file["CLAUDE_RC_DIR"],
		name:    rcWindowName(c),
		cmd:     rcCommand(c, file["CLAUDE_RC_PERMISSION_MODE"]),
		windows: c.windowNames,
		now:     time.Now,
		exists:  isDir,
	}
	k.start = func(ctx context.Context) error {
		// Only into a tmux session that already exists. Creating the session is
		// the core keeper's job, and on a Mac it must wait for the tmux keeper;
		// doing it here as well would be a second path to get wrong.
		if !c.sessionExists(ctx) {
			return fmt.Errorf("tmux session %q is not running yet", c.SessionName)
		}
		out, err := exec.CommandContext(ctx, "tmux", "new-window", "-d",
			"-t", c.SessionName, "-n", k.name, "-c", k.dir, k.cmd).CombinedOutput()
		if err != nil {
			return fmt.Errorf("tmux: %s", strings.TrimSpace(string(out)))
		}
		return nil
	}
	return k
}

// observe starts the server if its window is absent. Asked as a state, like the
// core keeper, so an agent starting while the server is down also recovers it.
func (k *rcKeeper) observe(ctx context.Context) {
	if k.dir == "" {
		return
	}
	if !k.exists(k.dir) {
		return // a typo in the env file is not worth a restart loop
	}
	names, err := k.windows(ctx)
	if err != nil {
		return // cannot tell; the next report asks again
	}
	for _, n := range names {
		if n == k.name {
			k.attempts = 0
			return
		}
	}

	now := k.now()
	if !k.next.IsZero() && now.Before(k.next) {
		return
	}
	k.attempts++
	k.next = now.Add(coreBackoff(k.attempts))
	if err := k.start(ctx); err != nil {
		log.Printf("node: remote-control server start failed (attempt %d, next in %s): %v",
			k.attempts, coreBackoff(k.attempts), err)
		return
	}
	log.Printf("node: remote-control server was not running; started %s in %s", k.name, k.dir)
}
