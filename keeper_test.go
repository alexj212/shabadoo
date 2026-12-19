package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// keeperState points the keeper's pid file at a temporary directory, so no
// test reads or writes the real ~/.config/shabadoo.
func keeperState(t *testing.T) {
	t.Helper()
	t.Setenv("SHABADOO_SOCKET", filepath.Join(t.TempDir(), "agent.sock"))
}

// launch waits for the keeper only when one is alive, so this must tell a live
// pid from a dead one: a check that always said "alive" would make every
// launch on every host wait six seconds, and one that always said "dead" would
// make the keeper pointless. Pinned as the pair, plus the two doubts.
func TestKeeperAliveTellsALivePidFromADeadOne(t *testing.T) {
	keeperState(t)
	if keeperAlive() {
		t.Fatal("no pid file should read as not alive")
	}

	write := func(s string) {
		if err := os.WriteFile(keeperPidPath(), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(strconv.Itoa(os.Getpid()) + "\n")
	if !keeperAlive() {
		t.Fatal("this test's own pid should read as alive")
	}

	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	write(strconv.Itoa(dead.Process.Pid))
	if keeperAlive() {
		t.Fatal("an exited process should read as not alive")
	}

	write("not a pid")
	if keeperAlive() {
		t.Fatal("garbage should read as not alive")
	}
}

// Restarting the keeper orphans the running server, so setup restarts it only
// when it must.
func TestKeeperIsReloadedOnlyWhenItMustBe(t *testing.T) {
	a, b := []byte("plist one"), []byte("plist two")
	if keeperNeedsReload(a, a, true) {
		t.Error("an unchanged plist on a loaded job must be left running")
	}
	if !keeperNeedsReload(a, b, true) {
		t.Error("a changed plist must be reloaded")
	}
	if !keeperNeedsReload(a, a, false) {
		t.Error("a job that is not loaded must be loaded")
	}
	if !keeperNeedsReload(nil, a, false) {
		t.Error("a first install must be loaded")
	}
}

// The keeper starts a server with NO sessions and relies on it staying up. That
// is exit-empty off; without it tmux exits the moment it has no session, and
// the keeper would start a server every two seconds that nothing could use.
// Run against a private socket (TMUX_TMPDIR, $TMUX unset), never the user's.
func TestKeptServerStaysUpWithNoSessions(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	dir, err := os.MkdirTemp("/tmp", "kt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("TMUX_TMPDIR", dir)
	if v, ok := os.LookupEnv("TMUX"); ok {
		os.Unsetenv("TMUX") // inside a pane, $TMUX would win over TMUX_TMPDIR
		t.Cleanup(func() { os.Setenv("TMUX", v) })
	}
	t.Cleanup(func() { exec.Command("tmux", "kill-server").Run() })

	ctx := context.Background()
	if tmuxServerRunning(ctx) {
		t.Fatal("the private socket already has a server; the test is not isolated")
	}
	if err := startKeptServer(ctx); err != nil {
		t.Fatal(err)
	}
	if !tmuxServerRunning(ctx) {
		t.Fatal("the kept server is not running after start")
	}
	out, _ := exec.Command("tmux", "list-sessions", "-F", "#{session_name}").Output()
	if s := strings.TrimSpace(string(out)); s != "" {
		t.Fatalf("the kept server should have no sessions, has %q", s)
	}
	// Asking must not start a server: show-options on a dead socket stays dead.
	exec.Command("tmux", "kill-server").Run()
	if tmuxServerRunning(ctx) || tmuxServerRunning(ctx) {
		t.Fatal("checking for a server started one")
	}
}
