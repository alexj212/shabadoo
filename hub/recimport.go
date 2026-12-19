package hub

// recimport.go — handing an uploaded recording to the node that runs minutes,
// and acting on what it reports. Design: docs/recordings.md, "The node side".
//
// The coordinator only ASKS: the op returns at once and the node imports in the
// background, because even an import without transcription decodes the audio
// (20-24 s for 3 hours, measured by minutes), too close to the 25 s a node
// command may take. The node reports the outcome by minutes' exit code.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"
)

// Exit codes of `minutes import`, from minutes-wsl (minutes b7be656).
const (
	importOK       = 0  // imported, or already imported (deduplicated by audio SHA-256)
	importBad      = 1  // undecodable, or the checksum disagrees with the details
	importUsage    = 2  // usage error
	importConflict = 3  // the id already holds different audio
	importLater    = 75 // lock held, a write failed, or transcription failed after import
)

const (
	firstResend = 5 * time.Minute
	laterResend = time.Hour
	// importOverdue: a recording still not imported this long after its audio
	// arrived is told to a person once, whatever the reason (minutes missing,
	// the node offline, 75 forever). Asked for by shaba-esp32.
	importOverdue = 24 * time.Hour
)

// notifyRecording tells a person about one recording. The id and an outcome
// only: never a title, a position or a transcript. A variable so tests can see
// what would be sent.
var notifyRecording = func(id, text string) {
	if AppriseURL == "" {
		log.Printf("hub: recording %s: %s (no notifier configured)", id, text)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), appriseTimeout)
		defer cancel()
		if err := postApprise(ctx, "Recording needs a look", "Recording "+id+": "+text+".", "", "warning"); err != nil {
			log.Printf("hub: recording %s: notify: %v", id, err)
		}
	}()
}

// SetRecordingsNode names the node that imports recordings.
func (rs *RecordingStore) SetRecordingsNode(node string) { rs.node = node }

// dueForImport decides whether a complete recording should be sent to the node
// now: once its wait for late details has passed, at once the first time, then
// after 5 minutes, then hourly. The node normally reports on its own; the
// resends are the backstop for a node that was offline or restarted.
func dueForImport(waitUntil, sentAt int64, sends int, now time.Time) bool {
	n := now.Unix()
	if n < waitUntil {
		return false
	}
	switch {
	case sends == 0:
		return true
	case sends == 1:
		return n-sentAt >= int64(firstResend.Seconds())
	default:
		return n-sentAt >= int64(laterResend.Seconds())
	}
}

type pendingImport struct {
	tenant, id, sha256 string
	sentAt             int64
	sends              int
	waitUntil          int64
}

// SweepRecordings sends every recording that is due to the import node. Called
// from the coordinator's 2-minute tick, and right after an upload completes.
func (h *Hub) SweepRecordings(ctx context.Context) {
	rs := h.recordings
	if rs == nil {
		return
	}
	rows, err := h.store.db.QueryContext(ctx, `SELECT tenant, id, sha256, sent_at, sends, wait_until, audio_at, overdue
		FROM recordings WHERE state = 'complete'`)
	if err != nil {
		return
	}
	var due, overdue []pendingImport
	for rows.Next() {
		var p pendingImport
		var audioAt int64
		var told int
		if rows.Scan(&p.tenant, &p.id, &p.sha256, &p.sentAt, &p.sends, &p.waitUntil, &audioAt, &told) != nil {
			continue
		}
		if dueForImport(p.waitUntil, p.sentAt, p.sends, h.now()) {
			due = append(due, p)
		}
		if told == 0 && audioAt > 0 && h.now().Sub(time.Unix(audioAt, 0)) >= importOverdue {
			overdue = append(overdue, p)
		}
	}
	rows.Close()

	for _, p := range overdue {
		// Claim the notice before sending it: two sweeps can run at once (the
		// tick and one kicked by an upload), and only the one whose UPDATE
		// changed the row may tell a person.
		if h.claimOverdue(ctx, p.tenant, p.id) {
			notifyRecording(p.id, "still not imported a day after it was uploaded; its files are kept on the coordinator")
		}
	}

	for _, p := range due {
		if rs.node == "" || !h.IsOnline(p.tenant, rs.node) {
			continue // the resend picks it up when the node is back
		}
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		_, err := h.Call(cctx, p.tenant, rs.node, "recording_import",
			map[string]string{"id": p.id, "sha256": p.sha256})
		cancel()
		if err != nil {
			log.Printf("hub: recording %s: asking %s to import: %v", p.id, rs.node, err)
			continue
		}
		h.store.db.ExecContext(ctx, `UPDATE recordings SET sent_at = ?, sends = sends + 1, updated = ?
			WHERE tenant = ? AND id = ? AND state = 'complete'`, h.now().Unix(), h.now().Unix(), p.tenant, p.id)
	}
}

// claimOverdue marks a recording as told-overdue and reports whether THIS call
// made the change. Only the caller that gets true may notify, so two sweeps
// running at once cannot both tell a person.
func (h *Hub) claimOverdue(ctx context.Context, tenant, id string) bool {
	res, err := h.store.db.ExecContext(ctx, `UPDATE recordings SET overdue = 1
		WHERE tenant = ? AND id = ? AND overdue = 0`, tenant, id)
	if err != nil {
		log.Printf("hub: recording %s: could not mark it overdue: %v", id, err)
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// applyImportResult acts on the node's report. Only exit 0 deletes anything:
// deleting audio that was never imported is the one mistake this flow must not
// make. It returns the state the recording is left in.
func (h *Hub) applyImportResult(ctx context.Context, tenant, id string, exit int) (string, error) {
	rs := h.recordings
	tn := h.store.Tenant(tenant)
	row, ok, err := tn.recording(ctx, id)
	if err != nil || !ok {
		return "", fmt.Errorf("no such recording")
	}
	now := h.now()
	notify := ""
	switch exit {
	case importOK:
		os.Remove(rs.path(tenant, id, "audio"))
		os.Remove(rs.path(tenant, id, "meta"))
		row.State = "imported"
	case importLater:
		// Keep everything; the resend tries again.
		return row.State, nil
	case importConflict:
		row.State = "conflict"
		notify = "the id already holds different audio on the import node"
	default: // 1, 2, anything else
		row.State = "failed"
		notify = "the import node could not import it (minutes exit " + strconv.Itoa(exit) + ")"
	}
	if err := tn.saveRecording(ctx, row, now); err != nil {
		return "", err
	}
	tn.Audit(ctx, AuditEntry{Actor: "agent:" + rs.node, Action: "recording." + row.State,
		Target: id, Detail: "exit=" + strconv.Itoa(exit)}, now)
	if notify != "" {
		notifyRecording(id, notify+"; its files are kept on the coordinator")
	}
	return row.State, nil
}

// RecordingRoutes registers the agent-plane endpoints the import node uses.
// Authenticated per request with the agent's token, and only the configured
// import node may use them.
func (h *Hub) RecordingRoutes(mux *http.ServeMux) {
	node := func(w http.ResponseWriter, r *http.Request) (*conn, string, bool) {
		c, ok := h.authed(r)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return nil, "", false
		}
		if h.recordings == nil || h.recordings.node == "" || c.node != h.recordings.node {
			http.Error(w, "this node does not import recordings", http.StatusForbidden)
			return nil, "", false
		}
		id := r.PathValue("id")
		if !validRecordingID(id) {
			http.Error(w, "bad recording id", http.StatusBadRequest)
			return nil, "", false
		}
		return c, id, true
	}

	mux.HandleFunc("GET /agent/recordings/{id}/{part}", func(w http.ResponseWriter, r *http.Request) {
		c, id, ok := node(w, r)
		if !ok {
			return
		}
		part := r.PathValue("part")
		if part != "audio" && part != "meta" {
			http.Error(w, "no such part", http.StatusNotFound)
			return
		}
		row, found, _ := h.store.Tenant(c.tenant).recording(r.Context(), id)
		if !found || row.State != "complete" {
			http.Error(w, "not waiting to be imported", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		if part == "audio" {
			w.Header().Set("X-Shabadoo-SHA256", row.SHA256)
		}
		http.ServeFile(w, r, h.recordings.path(c.tenant, id, part))
	})

	mux.HandleFunc("POST /agent/recordings/{id}/result", func(w http.ResponseWriter, r *http.Request) {
		c, id, ok := node(w, r)
		if !ok {
			return
		}
		var req struct {
			Exit int `json:"exit"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil {
			http.Error(w, "bad result", http.StatusBadRequest)
			return
		}
		state, err := h.applyImportResult(r.Context(), c.tenant, id, req.Exit)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]string{"id": id, "state": state})
	})

	// A transcription that failed leaves the recording safe on the node but
	// never transcribed, and nothing else would say so. Told to a person, id
	// only. (One cut short by a restart cannot report at all; re-running those
	// is minutes' business, since it knows which recordings lack a transcript.)
	mux.HandleFunc("POST /agent/recordings/{id}/transcribed", func(w http.ResponseWriter, r *http.Request) {
		_, id, ok := node(w, r)
		if !ok {
			return
		}
		var req struct {
			Exit int `json:"exit"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil {
			http.Error(w, "bad result", http.StatusBadRequest)
			return
		}
		if req.Exit != 0 {
			notifyRecording(id, "imported, but its transcription failed (minutes exit "+strconv.Itoa(req.Exit)+
				"); `minutes transcribe` can be rerun")
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
