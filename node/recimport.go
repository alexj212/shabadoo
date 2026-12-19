package node

// recimport.go — the import node's half of receiving recordings
// (docs/recordings.md). The coordinator sends `recording_import`; this answers
// at once and does the work in the background, because importing decodes the
// audio and can take longer than a node command may. It fetches both files,
// checks the audio against the receipt, runs `minutes import --no-transcribe`,
// reports minutes' exit code, and on success starts the transcription.
//
// Recordings are private, so nothing here logs a title, a position or a
// transcript: the id and the exit code only.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var recordingIDRe = regexp.MustCompile(`^[0-9]{6}-[0-9a-f]{4}$`)

// importTimeout bounds one background import, generously: minutes measured
// 20-24 s for a 3-hour recording, and a loaded host is slower.
const importTimeout = 15 * time.Minute

// minutesBin is what runs the import; a variable so tests can point it at a
// stand-in.
var minutesBin = "minutes"

var importBusy sync.Mutex // one import at a time per node

func (c *Client) recordingImport(payload []byte) (any, error) {
	var req struct {
		ID     string `json:"id"`
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(payload, &req); err != nil || !recordingIDRe.MatchString(req.ID) || len(req.SHA256) != 64 {
		return nil, errors.New("recording_import needs a valid id and sha256")
	}
	if !importBusy.TryLock() {
		// Not an error: the coordinator resends, and minutes' own lock would
		// answer 75 anyway.
		return map[string]any{"accepted": false, "reason": "another import is running"}, nil
	}
	go func() {
		defer importBusy.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), importTimeout)
		defer cancel()
		exit := c.importOne(ctx, req.ID, req.SHA256)
		c.reportImport(ctx, req.ID, exit)
	}()
	return map[string]any{"accepted": true}, nil
}

// importOne returns minutes' exit code, or 75 (try later) when the files could
// not be fetched, so the coordinator keeps them and resends.
func (c *Client) importOne(ctx context.Context, id, want string) int {
	dir, err := os.MkdirTemp("", "shabadoo-rec-")
	if err != nil {
		log.Printf("node: recording %s: temp dir: %v", id, err)
		return 75
	}
	defer os.RemoveAll(dir)
	os.Chmod(dir, 0o700)

	audio, meta := filepath.Join(dir, id+".ogg"), filepath.Join(dir, id+".meta.json")
	got, err := c.fetchTo(ctx, "/agent/recordings/"+id+"/audio", audio)
	if err != nil {
		log.Printf("node: recording %s: fetch audio: %v", id, err)
		return 75
	}
	if got != want {
		// What arrived is not what was receipted: never import it. A transfer
		// fault is far likelier than anything else, so try again later.
		log.Printf("node: recording %s: audio checksum does not match the receipt", id)
		return 75
	}
	if _, err := c.fetchTo(ctx, "/agent/recordings/"+id+"/meta", meta); err != nil {
		log.Printf("node: recording %s: fetch details: %v", id, err)
		return 75
	}

	exit, first := runMinutes(ctx, "import", "--no-transcribe", "--meta", meta, audio)
	log.Printf("node: recording %s: minutes import exit %d", id, exit)
	if exit == 0 {
		if mid := importedID(first); mid != "" {
			c.startTranscription(id, mid)
		}
	}
	return exit
}

func (c *Client) fetchTo(ctx context.Context, path, dst string) (string, error) {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	sum, err := c.download(ctx, path, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return sum, err
}

// runMinutes runs minutes and returns its exit code and the first line of its
// output, which names the recording ("imported <ID>" / "already imported <ID>").
// A minutes that cannot be started at all counts as 75: the binary may be
// mid-upgrade, and the coordinator should keep the files and try again.
func runMinutes(ctx context.Context, args ...string) (int, string) {
	cmd := exec.CommandContext(ctx, minutesBin, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	first, _, _ := strings.Cut(out.String(), "\n")
	first = strings.TrimSpace(first)
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0, first
	case errors.As(err, &ee) && ee.ExitCode() >= 0:
		return ee.ExitCode(), first
	default:
		log.Printf("node: minutes did not run: %v", err)
		return 75, first
	}
}

// importedID reads the recording id minutes printed on success.
func importedID(first string) string {
	for _, p := range []string{"already imported ", "imported "} {
		if rest, ok := strings.CutPrefix(first, p); ok {
			if f := strings.Fields(rest); len(f) > 0 {
				return f[0]
			}
		}
	}
	return ""
}

// startTranscription runs `minutes transcribe <ID>` without waiting. minutes
// can rerun it after an interruption and refuses a second run of the same
// recording, so nothing here coordinates it; its outcome never affects the
// coordinator's copy, which is already deleted.
// It reports the exit code to the coordinator, which tells a person when it
// failed: otherwise the recording would sit untranscribed with only a log
// line to show for it.
func (c *Client) startTranscription(recID, minutesID string) {
	cmd := exec.Command(minutesBin, "transcribe", minutesID)
	if err := cmd.Start(); err != nil {
		log.Printf("node: recording %s: could not start transcription: %v", recID, err)
		c.reportTranscription(recID, 75)
		return
	}
	go func() {
		err := cmd.Wait()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else if err != nil {
			code = 75
		}
		log.Printf("node: recording %s: transcription finished, exit %d", recID, code)
		c.reportTranscription(recID, code)
	}()
}

func (c *Client) reportTranscription(recID string, exit int) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := c.post(ctx, "/agent/recordings/"+recID+"/transcribed",
		[]byte(fmt.Sprintf(`{"exit":%d}`, exit)), c.tokenValue())
	if err != nil {
		log.Printf("node: recording %s: could not report the transcription: %v", recID, err)
		return
	}
	resp.Body.Close()
}

func (c *Client) reportImport(ctx context.Context, id string, exit int) {
	body := fmt.Sprintf(`{"exit":%d}`, exit)
	for attempt := 0; attempt < 3; attempt++ {
		resp, err := c.post(ctx, "/agent/recordings/"+id+"/result", []byte(body), c.tokenValue())
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode/100 == 2 {
				return
			}
			log.Printf("node: recording %s: result refused: %s", id, resp.Status)
			return
		}
		time.Sleep(time.Duration(attempt+1) * 5 * time.Second)
	}
	// Not reported: the coordinator's resend will ask again, and minutes
	// answers "already imported" (exit 0) the second time.
	log.Printf("node: recording %s: could not report the result; the coordinator will resend", id)
}
