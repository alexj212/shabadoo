package hub

// recordings.go — receiving recordings from the wearable's phone app.
//
// The design, and why it lives in the coordinator, is docs/recordings.md. In
// short: the app uploads the audio and a small details file with a
// recorder-scoped token; both are written outside the backed-up data
// directory; a receipt says `complete` only once both are safely on disk and
// the audio's checksum matches the one in the details, because the app deletes
// the wearable's copy on that answer.
//
// What a recording reveals (voices, where it was made, its title) never goes
// into hub.db, a log line, the audit log or the dashboard. Receipts hold an
// id, a checksum, a size and a state.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	recordingMaxAudio = 25 << 20 // the largest recording is about 22 MB
	recordingMaxMeta  = 16 << 10 // the details file is under 1 KB today
	// recordingConcurrent bounds uploads in flight across the coordinator, so
	// a burst cannot crowd out the work every node depends on.
	recordingConcurrent = 2
	// lateDetailsWait: the wearable can add a position and the clock time up to
	// 10 minutes after a recording starts, so an import waits this long after
	// the audio arrived when either is still missing.
	lateDetailsWait = 11 * time.Minute
	retryLater      = "30" // seconds, for the 503s
)

var recordingIDRe = regexp.MustCompile(`^[0-9]{6}-[0-9a-f]{4}$`)

// validRecordingID: the id becomes a file name, so it is checked before any
// path is built from it.
func validRecordingID(id string) bool { return recordingIDRe.MatchString(id) }

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// RecordingStore holds uploaded recordings on disk until a node imports them.
type RecordingStore struct {
	dir   string
	node  string // the node that imports them; "" leaves them waiting
	// marker, when set, is a file that must exist in dir before any upload is
	// accepted. The recordings live on a disk kept out of the host's backups,
	// mounted over dir; if that mount ever fails (at boot, or Docker starting
	// first), dir is just a folder on the backed-up disk, and recordings would
	// land there silently. The marker is on the separate disk, so its absence
	// means "not mounted" and every upload gets 503. Asked for by homelab.
	marker string
	quota int64
	slots chan struct{}
	mu    sync.Mutex // serialises writes to one recording's files and receipt
}

// OpenRecordingStore uses dir, which must not be inside a backed-up directory
// (a deleted recording would live on in backups). quota bounds the total bytes
// held at once.
func OpenRecordingStore(dir string, quota int64) (*RecordingStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	sweepTemps(dir)
	return &RecordingStore{dir: dir, quota: quota, slots: make(chan struct{}, recordingConcurrent)}, nil
}

func (rs *RecordingStore) path(tenant, id, part string) string {
	ext := ".ogg"
	if part == "meta" {
		ext = ".meta.json"
	}
	return filepath.Join(rs.dir, tenant, id+ext)
}

// used is the bytes currently held, measured from the disk rather than
// tracked, so a crash mid-write cannot leave the count wrong.
func (rs *RecordingStore) used() int64 {
	var n int64
	filepath.WalkDir(rs.dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// writeTemp streams body to a temp file in dir and fsyncs it, returning its
// path, hex SHA-256 and size, or errTooLarge past max. It takes no lock: a
// slow or stalled upload must not hold up anyone else's (found by shaba-esp32,
// where one stalled body blocked every other upload). The caller commits or
// removes the file.
func writeTemp(dir string, body io.Reader, max int64) (string, string, int64, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", 0, err
	}
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return "", "", 0, err
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(body, max+1))
	if err == nil && n > max {
		err = errTooLarge
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", "", 0, err
	}
	return tmp.Name(), hex.EncodeToString(sum.Sum(nil)), n, nil
}

// commitFile renames a written temp file into place and fsyncs the directory,
// so the rename itself survives a power cut. `complete` is answered after
// this, and the app deletes its copy on that answer.
func commitFile(tmp, dst string) error {
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// idleReader extends the request's read deadline each time data arrives, so a
// slow upload that keeps moving is fine and one that stops is cut off after
// uploadIdle instead of holding a connection, a slot and a temp file forever.
type idleReader struct {
	r  io.Reader
	rc *http.ResponseController
}

var uploadIdle = 60 * time.Second // a var so a test can shorten it

func (ir idleReader) Read(p []byte) (int, error) {
	ir.rc.SetReadDeadline(time.Now().Add(uploadIdle))
	return ir.r.Read(p)
}

// sweepTemps removes upload temp files left by a crash; they count against the
// quota otherwise. Only at startup, when no upload can be in flight.
func sweepTemps(dir string) {
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasPrefix(d.Name(), ".upload-") {
			os.Remove(path)
		}
		return nil
	})
}

var errTooLarge = errors.New("too large")

// recordingMeta is the part of the details file the coordinator reads. Unknown
// fields are ignored, and the file itself is stored and passed on byte for
// byte, never re-serialised.
type recordingMeta struct {
	ID    string `json:"id"`
	Audio struct {
		SHA256 string `json:"sha256"`
	} `json:"audio"`
	StartedAt string `json:"started_at"`
	Location  struct {
		Status string `json:"status"`
	} `json:"location"`
}

// needsLateDetails: the position or the clock time may still arrive.
func (m recordingMeta) needsLateDetails() bool {
	return m.StartedAt == "" || m.Location.Status == "" || m.Location.Status == "unknown"
}

func readMeta(path string) (recordingMeta, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return recordingMeta{}, false
	}
	var m recordingMeta
	if json.Unmarshal(b, &m) != nil {
		return recordingMeta{}, false
	}
	return m, true
}

// Receipt is what both uploads return. sha256 and size are computed from the
// bytes written, never taken from the client.
type Receipt struct {
	ID       string `json:"id"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Complete bool   `json:"complete"`
}

// recordingRow is a receipt as stored.
type recordingRow struct {
	ID, Device, SHA256, State string
	Size                      int64
	Meta                      bool
	AudioAt, WaitUntil        int64
}

func (t *Tenant) recording(ctx context.Context, id string) (recordingRow, bool, error) {
	var r recordingRow
	var meta int
	err := t.s.db.QueryRowContext(ctx, `SELECT id, device, sha256, size, meta, state, audio_at, wait_until
		FROM recordings WHERE tenant = ? AND id = ?`, t.id, id).
		Scan(&r.ID, &r.Device, &r.SHA256, &r.Size, &meta, &r.State, &r.AudioAt, &r.WaitUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return recordingRow{}, false, nil
	}
	r.Meta = meta != 0
	return r, err == nil, err
}

func (t *Tenant) saveRecording(ctx context.Context, r recordingRow, now time.Time) error {
	meta := 0
	if r.Meta {
		meta = 1
	}
	_, err := t.s.db.ExecContext(ctx, `INSERT INTO recordings
		(tenant, id, device, sha256, size, meta, state, audio_at, wait_until, created, updated)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant, id) DO UPDATE SET device = excluded.device, sha256 = excluded.sha256,
		size = excluded.size, meta = excluded.meta, state = excluded.state,
		audio_at = excluded.audio_at, wait_until = excluded.wait_until, updated = excluded.updated`,
		t.id, r.ID, r.Device, r.SHA256, r.Size, meta, r.State, r.AudioAt, r.WaitUntil, now.Unix(), now.Unix())
	return err
}

// settle decides whether a row is complete, and when its import may start.
// Rows already past `complete` keep their state.
func (rs *RecordingStore) settle(tenant string, r *recordingRow, now time.Time) {
	if r.State != "" && r.State != "received" {
		return
	}
	r.State = "received"
	if r.SHA256 == "" || !r.Meta {
		return
	}
	m, ok := readMeta(rs.path(tenant, r.ID, "meta"))
	if !ok || m.Audio.SHA256 != r.SHA256 {
		return
	}
	r.State = "complete"
	r.WaitUntil = now.Unix()
	if m.needsLateDetails() {
		r.WaitUntil = time.Unix(r.AudioAt, 0).Add(lateDetailsWait).Unix()
	}
}

// receiptOf: complete means both halves are stored and agree. What happened at
// the import afterwards (failed, conflict) does not change that, and a receipt
// that flipped back would have the app retry a recording already accepted
// (found by shaba-esp32).
func receiptOf(r recordingRow) Receipt {
	done := r.State != "" && r.State != "received"
	return Receipt{ID: r.ID, SHA256: r.SHA256, Size: r.Size, Complete: done}
}

// putRecording handles PUT /api/recordings/{id}/audio and /meta.
func (h *humanAPI) putRecording(part string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rs := h.hub.recordings
		if rs == nil {
			http.Error(w, "recordings are not enabled on this coordinator", http.StatusNotFound)
			return
		}
		id := r.PathValue("id")
		if !validRecordingID(id) {
			http.Error(w, "bad recording id", http.StatusBadRequest)
			return
		}
		ident, _ := IdentityFrom(r.Context())
		tenant := tenantOf(r.Context())
		tn := h.scope(r.Context())
		ctx := r.Context()

		if !rs.volumeReady() {
			// 503, not 4xx: the app keeps the file and retries, which is right,
			// since the fault is the coordinator's disk, not the recording.
			w.Header().Set("Retry-After", retryLater)
			http.Error(w, "recording storage is not mounted, try later", http.StatusServiceUnavailable)
			return
		}

		declared := ""
		if part == "audio" {
			declared = r.Header.Get("X-Content-SHA256")
			if !sha256Re.MatchString(declared) {
				http.Error(w, "X-Content-SHA256 must be 64 lowercase hex characters", http.StatusBadRequest)
				return
			}
		}

		// Bounded: at most recordingConcurrent uploads at once. A full house is
		// "try later", never a refusal of the recording.
		select {
		case rs.slots <- struct{}{}:
			defer func() { <-rs.slots }()
		default:
			w.Header().Set("Retry-After", retryLater)
			http.Error(w, "too many uploads at once, try later", http.StatusServiceUnavailable)
			return
		}

		dir := filepath.Join(rs.dir, tenant)
		body := io.Reader(idleReader{r: r.Body, rc: http.NewResponseController(w)})

		// The slow part, reading the body, happens BEFORE the lock, so a stalled
		// upload holds only its own connection and slot. Everything is checked
		// again under the lock before anything is committed.
		var tmp, sum string
		var size int64
		var metaBody []byte
		var m recordingMeta
		switch part {
		case "audio":
			if row, _, _ := tn.recording(ctx, id); row.SHA256 != "" {
				// A repeat: the same audio gets the same receipt and nothing is
				// stored again (the files may be gone after import). Different
				// audio under the same id changes nothing.
				if row.SHA256 != declared {
					http.Error(w, "this id already holds different audio", http.StatusConflict)
					return
				}
				writeJSON(w, receiptOf(row))
				return
			}
			// Details that arrived first name the audio they describe; audio
			// that is not it could never become complete, and the app would
			// retry it forever.
			if old, ok := readMeta(rs.path(tenant, id, "meta")); ok && old.Audio.SHA256 != "" && old.Audio.SHA256 != declared {
				http.Error(w, "the details already stored describe different audio", http.StatusConflict)
				return
			}
			if rs.quota > 0 && rs.used()+recordingMaxAudio > rs.quota {
				w.Header().Set("Retry-After", retryLater)
				http.Error(w, "recording storage is full, try later", http.StatusServiceUnavailable)
				return
			}
			var err error
			tmp, sum, size, err = writeTemp(dir, body, recordingMaxAudio)
			if errors.Is(err, errTooLarge) {
				http.Error(w, "audio is over 25 MB", http.StatusRequestEntityTooLarge)
				return
			}
			if err != nil {
				w.Header().Set("Retry-After", retryLater)
				http.Error(w, "could not store the audio, try later", http.StatusServiceUnavailable)
				return
			}
			defer os.Remove(tmp) // a no-op once committed
			if sum != declared {
				http.Error(w, "the audio does not match X-Content-SHA256", http.StatusBadRequest)
				return
			}

		case "meta":
			b, err := io.ReadAll(io.LimitReader(body, recordingMaxMeta+1))
			if err != nil {
				w.Header().Set("Retry-After", retryLater)
				http.Error(w, "could not read the details, try later", http.StatusServiceUnavailable)
				return
			}
			if len(b) > recordingMaxMeta {
				http.Error(w, "details are over 16 KB", http.StatusRequestEntityTooLarge)
				return
			}
			if json.Unmarshal(b, &m) != nil || m.ID != id ||
				(m.Audio.SHA256 != "" && !sha256Re.MatchString(m.Audio.SHA256)) {
				http.Error(w, "details must be JSON whose id matches the URL", http.StatusBadRequest)
				return
			}
			metaBody = b
		}

		rs.mu.Lock()
		defer rs.mu.Unlock()

		row, _, err := tn.recording(ctx, id)
		if err != nil {
			w.Header().Set("Retry-After", retryLater)
			http.Error(w, "receipts unavailable, try later", http.StatusServiceUnavailable)
			return
		}
		row.ID = id
		if row.Device == "" {
			row.Device = strings.TrimPrefix(ident.Sub, "device:")
		}
		now := h.now()

		switch part {
		case "audio":
			if row.SHA256 != "" { // another upload of this id finished first
				if row.SHA256 != sum {
					http.Error(w, "this id already holds different audio", http.StatusConflict)
					return
				}
				writeJSON(w, receiptOf(row))
				return
			}
			if old, ok := readMeta(rs.path(tenant, id, "meta")); ok && old.Audio.SHA256 != "" && old.Audio.SHA256 != sum {
				http.Error(w, "the details already stored describe different audio", http.StatusConflict)
				return
			}
			if err := commitFile(tmp, rs.path(tenant, id, "audio")); err != nil {
				w.Header().Set("Retry-After", retryLater)
				http.Error(w, "could not store the audio, try later", http.StatusServiceUnavailable)
				return
			}
			row.SHA256, row.Size, row.AudioAt = sum, size, now.Unix()

		case "meta":
			if row.SHA256 != "" && m.Audio.SHA256 != "" && m.Audio.SHA256 != row.SHA256 {
				http.Error(w, "these details describe different audio", http.StatusConflict)
				return
			}
			// A known position is never replaced by an unknown one, and details
			// arriving once the recording is past `received` change nothing,
			// since it may already be on its way to the import node.
			old, had := readMeta(rs.path(tenant, id, "meta"))
			keepOld := had && old.Location.Status != "" && old.Location.Status != "unknown" &&
				(m.Location.Status == "" || m.Location.Status == "unknown")
			settled := row.State == "imported" || row.State == "failed" || row.State == "conflict"
			if !keepOld && !settled {
				t, _, _, err := writeTemp(dir, bytes.NewReader(metaBody), recordingMaxMeta)
				if err == nil {
					err = commitFile(t, rs.path(tenant, id, "meta"))
				}
				if err != nil {
					w.Header().Set("Retry-After", retryLater)
					http.Error(w, "could not store the details, try later", http.StatusServiceUnavailable)
					return
				}
			}
			row.Meta = true
		}

		rs.settle(tenant, &row, now)
		if err := tn.saveRecording(ctx, row, now); err != nil {
			// The files are on disk but the receipt is not: never answer
			// complete on that, so the app keeps its copy and retries.
			w.Header().Set("Retry-After", retryLater)
			http.Error(w, "could not save the receipt, try later", http.StatusServiceUnavailable)
			return
		}
		// The id and size only: never a title, a position or audio.
		tn.Audit(ctx, AuditEntry{Actor: actor(ctx), Action: "recording." + part, Target: id,
			Detail: "size=" + strconv.FormatInt(row.Size, 10) + " state=" + row.State}, now)
		if row.State == "complete" && row.WaitUntil <= now.Unix() {
			go h.hub.SweepRecordings(context.Background())
		}
		writeJSON(w, receiptOf(row))
	}
}

// RequireMarker refuses every upload unless name exists in the recordings
// directory. See the marker field.
func (rs *RecordingStore) RequireMarker(name string) { rs.marker = name }

// volumeReady reports whether uploads may be written: no marker is required,
// or it is present. Checked on every upload, so a mount that appears or
// disappears later is honoured without a restart.
func (rs *RecordingStore) volumeReady() bool {
	if rs.marker == "" {
		return true
	}
	_, err := os.Stat(filepath.Join(rs.dir, rs.marker))
	return err == nil
}

// SetRecordings enables the upload endpoints. nil leaves them answering 404.
func (h *Hub) SetRecordings(rs *RecordingStore) { h.recordings = rs }

func (rs *RecordingStore) String() string {
	return fmt.Sprintf("%s (quota %d MB)", rs.dir, rs.quota>>20)
}
