package hub

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestImportResendSchedule(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	at := func(ago time.Duration) int64 { return now.Add(-ago).Unix() }
	for _, tc := range []struct {
		name      string
		waitUntil int64
		sentAt    int64
		sends     int
		want      bool
	}{
		{"waiting for late details", now.Add(time.Minute).Unix(), 0, 0, false},
		{"never sent", at(0), 0, 0, true},
		{"sent once, 4 minutes ago", 0, at(4 * time.Minute), 1, false},
		{"sent once, 5 minutes ago", 0, at(5 * time.Minute), 1, true},
		{"sent twice, 30 minutes ago", 0, at(30 * time.Minute), 2, false},
		{"sent twice, an hour ago", 0, at(time.Hour), 2, true},
	} {
		if got := dueForImport(tc.waitUntil, tc.sentAt, tc.sends, now); got != tc.want {
			t.Errorf("%s: due = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Only a successful import deletes the coordinator's copy. Every other outcome
// keeps the files: deleting audio that was never imported is the one mistake
// this flow must not make. Pinned as the set, so a handler that deleted on any
// report fails three times.
func TestOnlyASuccessfulImportDeletesTheFiles(t *testing.T) {
	for _, tc := range []struct {
		exit  int
		state string
		kept  bool
	}{
		{importOK, "imported", false},
		{importLater, "complete", true},
		{importBad, "failed", true},
		{importConflict, "conflict", true},
		{importUsage, "failed", true},
	} {
		f := newRecFixture(t, 0)
		f.rs.SetRecordingsNode("wsl")
		audio := []byte("some audio")
		sha := shaOf(audio)
		f.put("audio", recID, audio, sha)
		f.put("meta", recID, meta(recID, sha, "fixed"), "")

		state, err := f.h.hub.applyImportResult(context.Background(), DefaultTenant, recID, tc.exit)
		if err != nil || state != tc.state {
			t.Errorf("exit %d: state %q (%v), want %q", tc.exit, state, err, tc.state)
		}
		_, aerr := os.Stat(f.rs.path(DefaultTenant, recID, "audio"))
		_, merr := os.Stat(f.rs.path(DefaultTenant, recID, "meta"))
		if kept := aerr == nil && merr == nil; kept != tc.kept {
			t.Errorf("exit %d: files kept = %v, want %v", tc.exit, kept, tc.kept)
		}
		// Receipts outlive the audio: after an import, the same upload is still
		// complete and nothing is stored again.
		if tc.exit == importOK {
			if code, rc := f.put("audio", recID, audio, sha); code != 200 || !rc.Complete {
				t.Errorf("re-upload after import: %d %+v, want 200 and complete", code, rc)
			}
			if _, err := os.Stat(f.rs.path(DefaultTenant, recID, "audio")); err == nil {
				t.Error("a re-upload after import stored the audio again")
			}
		}
	}
}

// The fetch and result endpoints are the import node's alone.
func TestOnlyTheImportNodeMayFetchARecording(t *testing.T) {
	f := newHubFixture(t)
	token := f.login(t) // logs in as "wsl"
	rs, err := OpenRecordingStore(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	f.hub.SetRecordings(rs)
	audio := []byte("fetch me")
	sha := shaOf(audio)
	os.MkdirAll(rs.dir+"/"+DefaultTenant, 0o700)
	os.WriteFile(rs.path(DefaultTenant, recID, "audio"), audio, 0o600)
	f.store.saveRecording(context.Background(),
		recordingRow{ID: recID, SHA256: sha, Size: int64(len(audio)), Meta: true, State: "complete"}, time.Now())

	mux := http.NewServeMux()
	f.hub.RecordingRoutes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	get := func() (int, string) {
		req, _ := http.NewRequest("GET", srv.URL+"/agent/recordings/"+recID+"/audio", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	rs.SetRecordingsNode("mac")
	if code, _ := get(); code != http.StatusForbidden {
		t.Errorf("another node fetching: status %d, want 403", code)
	}
	rs.SetRecordingsNode("wsl")
	if code, body := get(); code != 200 || body != string(audio) {
		t.Errorf("the import node fetching: status %d body %q, want 200 and the audio", code, body)
	}
}

// A recording still not imported a day after upload is told to a person, once,
// with the id only, whatever the reason (shaba-esp32: minutes missing would
// otherwise retry forever in silence).
func TestAnOverdueRecordingIsToldOnce(t *testing.T) {
	var told []string
	old := notifyRecording
	notifyRecording = func(id, text string) { told = append(told, id+": "+text) }
	t.Cleanup(func() { notifyRecording = old })

	f := newRecFixture(t, 0) // no import node: it can never be imported
	audio := []byte("w")
	sha := shaOf(audio)
	f.put("audio", recID, audio, sha)
	f.put("meta", recID, meta(recID, sha, "fixed"), "")

	f.h.hub.now = func() time.Time { return f.now.Add(23 * time.Hour) }
	f.h.hub.SweepRecordings(context.Background())
	if len(told) != 0 {
		t.Fatalf("told after 23 hours: %v", told)
	}
	f.h.hub.now = func() time.Time { return f.now.Add(25 * time.Hour) }
	f.h.hub.SweepRecordings(context.Background())
	f.h.hub.SweepRecordings(context.Background())
	if len(told) != 1 || !strings.HasPrefix(told[0], recID+":") {
		t.Fatalf("after 25 hours and two sweeps: %v; want exactly one notice naming the id", told)
	}
	if strings.Contains(told[0], "SECRET") || strings.Contains(told[0], "26.1") {
		t.Fatalf("the notice carries details: %q", told[0])
	}
}

// A failed transcription is told to a person; a successful one is not.
func TestAFailedTranscriptionIsTold(t *testing.T) {
	var told []string
	old := notifyRecording
	notifyRecording = func(id, text string) { told = append(told, id) }
	t.Cleanup(func() { notifyRecording = old })

	f := newHubFixture(t)
	token := f.login(t) // "wsl"
	rs, _ := OpenRecordingStore(t.TempDir(), 0)
	rs.SetRecordingsNode("wsl")
	f.hub.SetRecordings(rs)
	mux := http.NewServeMux()
	f.hub.RecordingRoutes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	report := func(exit string) int {
		req, _ := http.NewRequest("POST", srv.URL+"/agent/recordings/"+recID+"/transcribed", strings.NewReader(`{"exit":`+exit+`}`))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if report("0"); len(told) != 0 {
		t.Fatalf("a successful transcription was told: %v", told)
	}
	if report("75"); len(told) != 1 || told[0] != recID {
		t.Fatalf("a failed transcription: told %v, want the id once", told)
	}
}

// Only one claim of an overdue notice succeeds, so concurrent sweeps cannot
// both tell a person.
func TestOnlyOneSweepMayClaimAnOverdueNotice(t *testing.T) {
	f := newRecFixture(t, 0)
	audio := []byte("v")
	f.put("audio", recID, audio, shaOf(audio))
	ctx := context.Background()
	if !f.h.hub.claimOverdue(ctx, DefaultTenant, recID) {
		t.Fatal("the first claim failed")
	}
	if f.h.hub.claimOverdue(ctx, DefaultTenant, recID) {
		t.Fatal("a second claim also succeeded: two sweeps would both notify")
	}
}
