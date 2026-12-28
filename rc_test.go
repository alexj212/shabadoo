package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func testRCKeeper(windows []string, starts *int) (*rcKeeper, *time.Time) {
	now := time.Unix(1_800_000_000, 0)
	k := &rcKeeper{
		dir:     "/nonexistent/projects",
		name:    "rc-test",
		windows: func(context.Context) ([]string, error) { return windows, nil },
		start:   func(context.Context) error { *starts++; return nil },
		now:     func() time.Time { return now },
		exists:  func(string) bool { return true },
	}
	return k, &now
}

// The pair: a missing window is started, a present one is left alone. A keeper
// that always starts, or never does, fails one half.
func TestRCKeeperStartsOnlyWhenAbsent(t *testing.T) {
	var started int
	k, _ := testRCKeeper([]string{"wsl-1df88a1a", "homelab-wsl-4b602ded"}, &started)
	k.observe(context.Background())
	if started != 1 {
		t.Fatalf("absent window: started %d times, want 1", started)
	}

	started = 0
	k, _ = testRCKeeper([]string{"wsl-1df88a1a", "rc-test"}, &started)
	k.observe(context.Background())
	if started != 0 {
		t.Fatalf("present window: started %d times, want 0", started)
	}
}

func TestRCKeeperOffWithoutDir(t *testing.T) {
	var started int
	k, _ := testRCKeeper(nil, &started)
	k.dir = ""
	k.observe(context.Background())
	k.dir = "/x"
	k.exists = func(string) bool { return false }
	k.observe(context.Background())
	if started != 0 {
		t.Fatalf("started %d times with no usable directory, want 0", started)
	}
}

// An unreadable window list is "cannot tell", never "absent": starting on it
// would open a second server beside a running one.
func TestRCKeeperDoesNotStartWhenWindowsUnreadable(t *testing.T) {
	var started int
	k, _ := testRCKeeper(nil, &started)
	k.windows = func(context.Context) ([]string, error) { return nil, errors.New("no server") }
	k.observe(context.Background())
	if started != 0 {
		t.Fatalf("started %d times on an unreadable window list, want 0", started)
	}
}

func TestRCKeeperBacksOff(t *testing.T) {
	var started int
	k, now := testRCKeeper(nil, &started)
	k.observe(context.Background())
	k.observe(context.Background()) // same instant: inside the backoff
	if started != 1 {
		t.Fatalf("started %d times inside the backoff, want 1", started)
	}
	*now = now.Add(coreBackoffMin + time.Second)
	k.observe(context.Background())
	if started != 2 {
		t.Fatalf("started %d times after the backoff, want 2", started)
	}
}

func TestRCCommand(t *testing.T) {
	c := launchConfig{Bin: "claude", HostLabel: "wsl"}
	if got, want := rcCommand(c, "bypassPermissions"),
		"claude remote-control --name 'rc-wsl' --permission-mode 'bypassPermissions'"; got != want {
		t.Errorf("rcCommand = %q, want %q", got, want)
	}
	if got := rcCommand(c, ""); strings.Contains(got, "--permission-mode") {
		t.Errorf("no mode configured, but command passes one: %q", got)
	}
}

// A directory set after the agent started is picked up on the next report,
// with no restart. Paired: before the setting, nothing starts.
func TestRCKeeperPicksUpConfigWithoutRestart(t *testing.T) {
	var started int
	k, _ := testRCKeeper(nil, &started)
	setting := ""
	k.reload = func(k *rcKeeper) { k.dir = setting }

	k.observe(context.Background())
	if started != 0 {
		t.Fatalf("unset: started %d times, want 0", started)
	}
	setting = "/nonexistent/projects" // `shabadoo config set CLAUDE_RC_DIR …`
	k.observe(context.Background())
	if started != 1 {
		t.Fatalf("set after startup: started %d times, want 1", started)
	}
}
