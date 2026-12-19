package node

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestImportedIDReadsWhatMinutesPrints(t *testing.T) {
	for in, want := range map[string]string{
		"imported 2026-12-19-0100-000123-7f3a":         "2026-12-19-0100-000123-7f3a",
		"already imported 2026-12-19-0100-000123-7f3a": "2026-12-19-0100-000123-7f3a",
		"error: undecodable audio":                     "",
		"":                                             "",
	} {
		if got := importedID(in); got != want {
			t.Errorf("importedID(%q) = %q, want %q", in, got, want)
		}
	}
}

// runMinutes passes minutes' exit code through, since the coordinator acts on
// it: 0 deletes its copy, 75 keeps it, 1 and 3 stop and tell a person. Run
// against a stand-in script, so each code is a real process exit.
func TestRunMinutesPassesTheExitCodeThrough(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "minutes")
	old := minutesBin
	t.Cleanup(func() { minutesBin = old })
	minutesBin = script

	for _, tc := range []struct {
		body  string
		exit  int
		first string
	}{
		{"echo 'imported REC1'; echo second line; exit 0", 0, "imported REC1"},
		{"echo 'already imported REC1'; exit 0", 0, "already imported REC1"},
		{"echo 'locked'; exit 75", 75, "locked"},
		{"exit 3", 3, ""},
		{"exit 1", 1, ""},
	} {
		if err := os.WriteFile(script, []byte("#!/bin/sh\n"+tc.body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		exit, first := runMinutes(context.Background(), "import")
		if exit != tc.exit || first != tc.first {
			t.Errorf("%q: exit %d first %q, want %d %q", tc.body, exit, first, tc.exit, tc.first)
		}
	}

	// A minutes that cannot be started is "try later", never success.
	minutesBin = filepath.Join(dir, "no-such-minutes")
	if exit, _ := runMinutes(context.Background(), "import"); exit != 75 {
		t.Errorf("a missing minutes: exit %d, want 75", exit)
	}
}
