package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

const recID = "000123-7f3a"

type recFixture struct {
	t   *testing.T
	st  *Tenant
	rs  *RecordingStore
	h   *humanAPI
	dir string
	now time.Time
}

func newRecFixture(t *testing.T, quota int64) *recFixture {
	t.Helper()
	st := testStore(t)
	dir := t.TempDir()
	rs, err := OpenRecordingStore(dir, quota)
	if err != nil {
		t.Fatal(err)
	}
	hb := New(nil, st.s)
	hb.SetRecordings(rs)
	f := &recFixture{t: t, st: st, rs: rs, dir: dir, now: time.Unix(1797660000, 0)}
	f.h = &humanAPI{hub: hb, store: st.s, now: func() time.Time { return f.now }}
	return f
}

func (f *recFixture) put(part, id string, body []byte, sha string) (int, Receipt) {
	f.t.Helper()
	r := httptest.NewRequest("PUT", "/api/recordings/"+id+"/"+part, bytes.NewReader(body))
	r.SetPathValue("id", id)
	if sha != "" {
		r.Header.Set("X-Content-SHA256", sha)
	}
	r = r.WithContext(context.WithValue(r.Context(), identityKey{},
		Identity{Tenant: DefaultTenant, Sub: "device:phone", Scope: ScopeRecorder}))
	rec := httptest.NewRecorder()
	f.h.putRecording(part)(rec, r)
	var got Receipt
	json.Unmarshal(rec.Body.Bytes(), &got)
	return rec.Code, got
}

func shaOf(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func meta(id, sha, location string) []byte {
	loc := `{"status":"unknown","reason":"no fix"}`
	started := ``
	if location == "fixed" {
		loc = `{"status":"fixed","lat":26.1,"lon":-80.1,"accuracy_m":5,"age_s":2}`
		started = `"started_at":"2026-12-19T01:00:00-05:00",`
	}
	return []byte(fmt.Sprintf(`{"id":%q,"audio":{"sha256":%q,"codec":"opus","rate_hz":16000},%s"time_source":"iphone","location":%s,"title":"SECRET-TITLE-123","future_field":1}`,
		id, sha, started, loc))
}

// complete is the one answer the app deletes the wearable's copy on, so it must
// be true only once BOTH files are stored and agree. Pinned in both upload
// orders, with the incomplete half as the control.
func TestReceiptIsCompleteOnlyWhenBothHalvesAgree(t *testing.T) {
	audio := []byte("OggS fake opus audio")
	sha := shaOf(audio)

	f := newRecFixture(t, 0)
	code, rc := f.put("audio", recID, audio, sha)
	if code != 200 || rc.Complete || rc.SHA256 != sha || rc.Size != int64(len(audio)) {
		t.Fatalf("audio alone: %d %+v; want 200, not complete, the computed checksum and size", code, rc)
	}
	if code, rc = f.put("meta", recID, meta(recID, sha, "fixed"), ""); code != 200 || !rc.Complete {
		t.Fatalf("audio then details: %d %+v; want complete", code, rc)
	}

	g := newRecFixture(t, 0)
	if code, rc = g.put("meta", recID, meta(recID, sha, "fixed"), ""); code != 200 || rc.Complete {
		t.Fatalf("details alone: %d %+v; want 200, not complete", code, rc)
	}
	if code, rc = g.put("audio", recID, audio, sha); code != 200 || !rc.Complete {
		t.Fatalf("details then audio: %d %+v; want complete", code, rc)
	}
	if _, err := os.Stat(g.rs.path(DefaultTenant, recID, "audio")); err != nil {
		t.Fatalf("the audio is not on disk: %v", err)
	}
}

// The checksum is computed from the bytes written, never trusted: a body that
// does not match what the client declared is refused and not kept.
func TestAudioMustMatchItsDeclaredChecksum(t *testing.T) {
	f := newRecFixture(t, 0)
	audio := []byte("the real bytes")
	if code, _ := f.put("audio", recID, audio, shaOf([]byte("other bytes"))); code != http.StatusBadRequest {
		t.Fatalf("mismatched checksum: status %d, want 400", code)
	}
	if _, err := os.Stat(f.rs.path(DefaultTenant, recID, "audio")); !os.IsNotExist(err) {
		t.Fatal("a mismatched upload was kept on disk")
	}
	if code, _ := f.put("audio", recID, audio, ""); code != http.StatusBadRequest {
		t.Fatalf("no X-Content-SHA256: status %d, want 400", code)
	}
	if code, _ := f.put("audio", "../../etc", audio, shaOf(audio)); code != http.StatusBadRequest {
		t.Fatalf("a path in the id: status %d, want 400", code)
	}
}

func TestRepeatsAndConflicts(t *testing.T) {
	f := newRecFixture(t, 0)
	audio := []byte("audio one")
	sha := shaOf(audio)
	_, first := f.put("audio", recID, audio, sha)
	if code, again := f.put("audio", recID, audio, sha); code != 200 || again != first {
		t.Fatalf("the same audio again: %d %+v, want the same receipt %+v", code, again, first)
	}
	other := []byte("audio two")
	if code, _ := f.put("audio", recID, other, shaOf(other)); code != http.StatusConflict {
		t.Fatalf("different audio under the same id: status %d, want 409", code)
	}
	if code, _ := f.put("meta", recID, meta(recID, shaOf(other), "fixed"), ""); code != http.StatusConflict {
		t.Fatalf("details for different audio: status %d, want 409", code)
	}
	g := newRecFixture(t, 0)
	g.put("meta", recID, meta(recID, sha, "fixed"), "")
	if code, _ := g.put("audio", recID, other, shaOf(other)); code != http.StatusConflict {
		t.Fatalf("audio that the stored details do not describe: status %d, want 409", code)
	}
	if code, _ := f.put("meta", recID, meta("000999-aaaa", sha, "fixed"), ""); code != http.StatusBadRequest {
		t.Fatalf("details whose id differs from the URL: status %d, want 400", code)
	}
}

// A position can arrive after the recording, so details may be resent, but a
// known position must never be replaced by an unknown one.
func TestAKnownPositionIsNeverReplacedByUnknown(t *testing.T) {
	f := newRecFixture(t, 0)
	sha := shaOf([]byte("a"))
	f.put("meta", recID, meta(recID, sha, "fixed"), "")
	f.put("meta", recID, meta(recID, sha, "unknown"), "")
	if m, _ := readMeta(f.rs.path(DefaultTenant, recID, "meta")); m.Location.Status != "fixed" {
		t.Fatalf("location is %q after an unknown resend, want fixed", m.Location.Status)
	}
	g := newRecFixture(t, 0)
	g.put("meta", recID, meta(recID, sha, "unknown"), "")
	g.put("meta", recID, meta(recID, sha, "fixed"), "")
	if m, _ := readMeta(g.rs.path(DefaultTenant, recID, "meta")); m.Location.Status != "fixed" {
		t.Fatalf("a known position did not replace an unknown one: %q", m.Location.Status)
	}
}

// Missing position or clock time holds the import 11 minutes after the audio
// arrived, while the receipt still says complete at once.
func TestLateDetailsHoldTheImportNotTheReceipt(t *testing.T) {
	audio := []byte("x")
	sha := shaOf(audio)
	for _, tc := range []struct {
		loc  string
		wait time.Duration
	}{{"unknown", lateDetailsWait}, {"fixed", 0}} {
		f := newRecFixture(t, 0)
		f.put("audio", recID, audio, sha)
		_, rc := f.put("meta", recID, meta(recID, sha, tc.loc), "")
		row, _, _ := f.st.recording(context.Background(), recID)
		if !rc.Complete || row.WaitUntil != f.now.Add(tc.wait).Unix() {
			t.Errorf("location %s: complete %v, import waits until +%ds; want complete, +%ds",
				tc.loc, rc.Complete, row.WaitUntil-f.now.Unix(), int(tc.wait.Seconds()))
		}
	}
}

func TestUploadsAreBounded(t *testing.T) {
	f := newRecFixture(t, 1) // a one-byte quota: always full
	audio := []byte("y")
	rec := func(code int, want int, what string) {
		t.Helper()
		if code != want {
			t.Errorf("%s: status %d, want %d", what, code, want)
		}
	}
	code, _ := f.put("audio", recID, audio, shaOf(audio))
	rec(code, http.StatusServiceUnavailable, "a full quota")

	g := newRecFixture(t, 0)
	for range recordingConcurrent {
		g.rs.slots <- struct{}{}
	}
	code, _ = g.put("audio", recID, audio, shaOf(audio))
	rec(code, http.StatusServiceUnavailable, "every upload slot busy")
	for range recordingConcurrent {
		<-g.rs.slots
	}

	big := bytes.Repeat([]byte{0}, recordingMaxAudio+1)
	code, _ = g.put("audio", recID, big, shaOf(big))
	rec(code, http.StatusRequestEntityTooLarge, "audio over 25 MB")
	code, _ = g.put("meta", recID, bytes.Repeat([]byte(" "), recordingMaxMeta+1), "")
	rec(code, http.StatusRequestEntityTooLarge, "details over 16 KB")
}

// Nothing a recording reveals may reach hub.db or the audit log: an id, a
// checksum and a size describe the file without revealing it.
func TestNothingFromTheDetailsReachesTheDatabase(t *testing.T) {
	f := newRecFixture(t, 0)
	audio := []byte("z")
	f.put("audio", recID, audio, shaOf(audio))
	f.put("meta", recID, meta(recID, shaOf(audio), "fixed"), "")

	var dump strings.Builder
	for _, q := range []string{"SELECT * FROM recordings", "SELECT * FROM audit"} {
		rows, err := f.st.s.db.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			rows.Scan(ptrs...)
			fmt.Fprintln(&dump, vals...)
		}
		rows.Close()
	}
	if dump.Len() == 0 {
		t.Fatal("nothing was recorded at all, so this check proves nothing")
	}
	for _, secret := range []string{"SECRET-TITLE", "26.1", "-80.1", "fixed"} {
		if strings.Contains(dump.String(), secret) {
			t.Errorf("%q from the details file reached the database:\n%s", secret, dump.String())
		}
	}
}

// A recorder token reaches its two uploads and renewal, and nothing else, not
// even a GET. The full token is the control.
func TestRecorderScopeReachesOnlyItsUploads(t *testing.T) {
	d := NewDeviceStore()
	tokenFor := func(scope string) string {
		code := d.NewScopedEnrolCode(Identity{Tenant: "alex", Email: "a@example.com"}, scope)
		tok, _, err := d.Redeem(code, scope)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	h := Middleware(d, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	call := func(method, path, token string) int {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec.Code
	}
	rec, full := tokenFor(ScopeRecorder), tokenFor(ScopeFull)
	for _, tc := range []struct {
		method, path string
		recorder     int
	}{
		{"PUT", "/api/recordings/" + recID + "/audio", 200},
		{"PUT", "/api/recordings/" + recID + "/meta", 200},
		{"POST", "/api/devices/renew", 200},
		{"GET", "/api/sessions", 403},
		{"GET", "/api/devices", 403},
		{"GET", "/api/claude/events", 403},
		{"POST", "/api/send", 403},
		{"PUT", "/api/recordings/" + recID + "/other", 403},
		{"PUT", "/api/recordings/bad-id/audio", 403},
		{"GET", "/api/recordings/" + recID + "/audio", 403},
	} {
		if got := call(tc.method, tc.path, rec); got != tc.recorder {
			t.Errorf("recorder %s %s: status %d, want %d", tc.method, tc.path, got, tc.recorder)
		}
		if got := call(tc.method, tc.path, full); got != 200 {
			t.Errorf("full %s %s: status %d, want 200 (the middleware must not refuse it)", tc.method, tc.path, got)
		}
	}
}

// The pairing page declines a recorder code WITHOUT using it up, so the app
// can still redeem it; any other code redeems in a browser as before.
func TestBrowserDeclinesARecorderCodeWithoutUsingItUp(t *testing.T) {
	d := NewDeviceStore()
	mux := http.NewServeMux()
	d.PublicRoutes(mux)
	redeem := func(code string, browser bool) (int, string) {
		body := fmt.Sprintf(`{"code":%q,"label":"x","browser":%v}`, code, browser)
		r := httptest.NewRequest("POST", "/api/devices/redeem", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		b, _ := io.ReadAll(rec.Body)
		return rec.Code, string(b)
	}
	code := d.NewScopedEnrolCode(Identity{Tenant: "alex"}, ScopeRecorder)
	if st, body := redeem(code, true); st != http.StatusConflict || !strings.Contains(body, "Shaba Recorder app") {
		t.Fatalf("recorder code in a browser: %d %q; want 409 naming the app", st, body)
	}
	if st, body := redeem(code, false); st != 200 || !strings.Contains(body, `"scope":"recorder"`) {
		t.Fatalf("the app redeeming it after: %d %q; want 200 with scope recorder", st, body)
	}
	other := d.NewScopedEnrolCode(Identity{Tenant: "alex"}, ScopeRead)
	if st, _ := redeem(other, true); st != 200 {
		t.Fatalf("a read code in a browser: status %d, want 200", st)
	}
}

// settle is the last word on complete: both halves present AND agreeing.
func TestSettleRequiresMatchingChecksums(t *testing.T) {
	f := newRecFixture(t, 0)
	os.MkdirAll(f.dir+"/"+DefaultTenant, 0o700)
	os.WriteFile(f.rs.path(DefaultTenant, recID, "meta"), meta(recID, shaOf([]byte("A")), "fixed"), 0o600)
	row := recordingRow{ID: recID, SHA256: shaOf([]byte("B")), Meta: true, AudioAt: f.now.Unix()}
	f.rs.settle(DefaultTenant, &row, f.now)
	if row.State == "complete" {
		t.Fatal("details for different audio settled as complete")
	}
	row = recordingRow{ID: recID, SHA256: shaOf([]byte("A")), Meta: true, AudioAt: f.now.Unix()}
	f.rs.settle(DefaultTenant, &row, f.now)
	if row.State != "complete" {
		t.Fatalf("matching halves settled as %q, want complete", row.State)
	}
}

// serveRecordings puts the upload handlers behind a real HTTP server, so
// connection-level behaviour (a stalled body, a read deadline) is exercised.
func (f *recFixture) serve(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h(w, r.WithContext(context.WithValue(r.Context(), identityKey{},
				Identity{Tenant: DefaultTenant, Sub: "device:phone", Scope: ScopeRecorder})))
		}
	}
	mux.HandleFunc("PUT /api/recordings/{id}/audio", wrap(f.h.putRecording("audio")))
	mux.HandleFunc("PUT /api/recordings/{id}/meta", wrap(f.h.putRecording("meta")))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// stall starts an upload that sends a little and then stops, as a phone that
// loses signal does. Closing the returned func ends it.
func stall(t *testing.T, url string) func() {
	pr, pw := io.Pipe()
	req, _ := http.NewRequest("PUT", url+"/api/recordings/000001-aaaa/audio", pr)
	req.ContentLength = 100000
	req.Header.Set("X-Content-SHA256", strings.Repeat("a", 64))
	go func() {
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	pw.Write(bytes.Repeat([]byte{1}, 1000))
	return func() { pw.Close() }
}

// One stalled upload must not hold up anyone else's (found by shaba-esp32: the
// lock was held while the body was read, so a second recording got no answer).
func TestAStalledUploadDoesNotBlockAnother(t *testing.T) {
	f := newRecFixture(t, 0)
	srv := f.serve(t)
	defer stall(t, srv.URL)()
	waitFor(t, "the stalled upload to hold a slot", func() bool { return len(f.rs.slots) == 1 })

	audio := []byte("an ordinary upload")
	req, _ := http.NewRequest("PUT", srv.URL+"/api/recordings/"+recID+"/audio", bytes.NewReader(audio))
	req.Header.Set("X-Content-SHA256", shaOf(audio))
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("a second upload got no answer while another was stalled: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("second upload: status %d", resp.StatusCode)
	}
}

// A stalled body is cut off once it stops moving, freeing its slot and its
// temp file, rather than holding them for as long as a proxy allows.
func TestAStalledUploadIsCutOffWhenItStopsMoving(t *testing.T) {
	old := uploadIdle
	uploadIdle = 300 * time.Millisecond
	t.Cleanup(func() { uploadIdle = old })
	f := newRecFixture(t, 0)
	srv := f.serve(t)
	defer stall(t, srv.URL)()
	// First see it holding a slot: checking only for the release would pass
	// before the stalled upload had even arrived.
	waitFor(t, "the stalled upload to hold a slot", func() bool { return len(f.rs.slots) == 1 })

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		temps := 0
		filepathWalk(f.dir, func(name string) {
			if strings.HasPrefix(name, ".upload-") {
				temps++
			}
		})
		if len(f.rs.slots) == 0 && temps == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("after the idle deadline: %d slot(s) still held", len(f.rs.slots))
}

func filepathWalk(dir string, fn func(name string)) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			filepathWalk(dir+"/"+e.Name(), fn)
		} else {
			fn(e.Name())
		}
	}
}

// What happened at the import does not undo complete: a failed or conflicting
// import still has both halves stored (found by shaba-esp32).
func TestAFailedImportKeepsTheReceiptComplete(t *testing.T) {
	for _, state := range []string{"failed", "conflict", "imported"} {
		f := newRecFixture(t, 0)
		audio := []byte("q")
		sha := shaOf(audio)
		f.put("audio", recID, audio, sha)
		f.put("meta", recID, meta(recID, sha, "fixed"), "")
		row, _, _ := f.st.recording(context.Background(), recID)
		row.State = state
		f.st.saveRecording(context.Background(), row, f.now)
		if _, rc := f.put("meta", recID, meta(recID, sha, "fixed"), ""); !rc.Complete {
			t.Errorf("details resent after the import %s: complete = false", state)
		}
		if _, rc := f.put("audio", recID, audio, sha); !rc.Complete {
			t.Errorf("audio resent after the import %s: complete = false", state)
		}
	}
}

// Temp files left by a crash are cleared at startup; finished files are not.
func TestStartupClearsLeftoverTempFiles(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(dir+"/"+DefaultTenant, 0o700)
	os.WriteFile(dir+"/"+DefaultTenant+"/.upload-123", []byte("half"), 0o600)
	os.WriteFile(dir+"/"+DefaultTenant+"/"+recID+".ogg", []byte("whole"), 0o600)
	if _, err := OpenRecordingStore(dir, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir + "/" + DefaultTenant + "/.upload-123"); !os.IsNotExist(err) {
		t.Error("a leftover temp file survived startup")
	}
	if _, err := os.Stat(dir + "/" + DefaultTenant + "/" + recID + ".ogg"); err != nil {
		t.Error("startup removed a finished recording")
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// With a marker required, uploads are refused (503, retried) until the marker
// is present: a recordings disk that failed to mount must not leave uploads
// landing on the folder beneath it. The present case is the control.
func TestUploadsWaitForTheRecordingsDisk(t *testing.T) {
	f := newRecFixture(t, 0)
	f.rs.RequireMarker(".recordings-volume")
	audio := []byte("m")
	if code, _ := f.put("audio", recID, audio, shaOf(audio)); code != http.StatusServiceUnavailable {
		t.Fatalf("marker missing: status %d, want 503", code)
	}
	if _, err := os.Stat(f.rs.path(DefaultTenant, recID, "audio")); !os.IsNotExist(err) {
		t.Fatal("audio was written while the disk was not mounted")
	}
	os.WriteFile(f.dir+"/.recordings-volume", nil, 0o600)
	if code, _ := f.put("audio", recID, audio, shaOf(audio)); code != 200 {
		t.Fatalf("marker present: status %d, want 200", code)
	}
}
