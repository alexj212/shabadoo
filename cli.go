package main

// The operator CLI: the human API, reachable from a terminal.
//
// These commands speak the same endpoints the dashboard does and authenticate
// the same way the iOS app will — with a device token. That is deliberate:
// enrolling the CLI exercises the token path on every use, so the credential
// the app depends on is not first tried on the day the app ships.

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// tokenFile holds the CLI's own device token. Same directory as the agent key,
// same reasoning: per-host credentials the operator owns, outside the repo.
func tokenFile() string { return filepath.Join(home(), ".config", "shabadoo", "cli_token") }

// coordFile records which coordinator this host's CLI talks to, so the flag is
// needed once rather than on every command.
func coordFile() string { return filepath.Join(home(), ".config", "shabadoo", "coord") }

// resolveCoord picks the coordinator URL: the flag, then $SHABADOO_COORD, then
// the remembered file. Nothing is guessed — a wrong default would send an
// operator's keystrokes to a machine they did not name.
func resolveCoord(flagVal string) (string, error) {
	if flagVal != "" {
		return strings.TrimRight(flagVal, "/"), nil
	}
	if v := os.Getenv("SHABADOO_COORD"); v != "" {
		return strings.TrimRight(v, "/"), nil
	}
	if b, err := os.ReadFile(coordFile()); err == nil {
		if v := strings.TrimSpace(string(b)); v != "" {
			return strings.TrimRight(v, "/"), nil
		}
	}
	return "", fmt.Errorf("no coordinator: pass --coord URL, set $SHABADOO_COORD, or run `shabadoo pair --coord URL` once")
}

// client is a small typed wrapper over the human API.
type client struct {
	coord string
	token string

	// renewed guards the opportunistic renewal in noteExpiry: once per
	// process, and never recursively — renew() calls do(), which would
	// otherwise land straight back in noteExpiry.
	renewed bool
}

func newClient(coordFlag string) (*client, error) {
	coord, err := resolveCoord(coordFlag)
	if err != nil {
		return nil, err
	}
	c := &client{coord: coord}
	// A missing token is not an error here: a coordinator running
	// --trust-network or --insecure-no-access admits the call anyway, and
	// failing early would break those postures. The deployment itself runs
	// --device-tokens, so in practice an unenrolled CLI gets a 403 from `do`,
	// which is where the "not enrolled" hint lives.
	if b, err := os.ReadFile(tokenFile()); err == nil {
		c.token = strings.TrimSpace(string(b))
	}
	return c, nil
}

// doStream is do() for a body that should not be buffered — a 15 MB binary
// read into memory to be marshalled would be pure waste — with a timeout that
// suits an upload rather than an API call.
func (c *client) doStream(method, path string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequest(method, c.coord+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return out, nil
}

// renewBelow is how close to expiry the CLI renews itself.
//
// A device token lasts 90 days and nothing renewed it, so a CLI that had not
// been used in three months would find itself locked out — and recovering from
// THAT means restarting the coordinator with --bootstrap, because an expired
// credential cannot renew itself. 30 days is two months of chances to be run
// once, and once is a full fresh term.
const renewBelow = 30 * 24 * time.Hour

// noteExpiry reads the coordinator's expiry header and renews if the credential
// is getting old.
//
// Opportunistic rather than scheduled: the CLI has no daemon, and a cron entry
// is one more thing to install on every host. Any command the operator runs
// keeps the credential alive, which is the same bargain the dashboard makes.
func (c *client) noteExpiry(resp *http.Response) {
	if c.renewed || c.token == "" {
		return
	}
	unix, err := strconv.ParseInt(resp.Header.Get("X-Shabadoo-Token-Expires"), 10, 64)
	if err != nil || unix == 0 {
		return
	}
	if time.Until(time.Unix(unix, 0)) > renewBelow {
		return
	}
	// Once per process, and never recursively: renew() calls do(), which would
	// otherwise land back here.
	c.renewed = true
	if _, err := c.do("POST", "/api/devices/renew", nil); err != nil {
		warnf("this credential expires soon and could not be renewed: %v", err)
		return
	}
	warnf("credential was close to expiry; renewed for another 90 days")
}

func (c *client) do(method, path string, body any) ([]byte, error) {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.coord+path, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	// Longer than the coordinator's own 30 s call timeout, so a slow agent
	// produces the coordinator's error (which names the node and why) rather
	// than this client hanging up first with a bare `context deadline exceeded`.
	resp, err := (&http.Client{Timeout: 45 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	c.noteExpiry(resp)
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 400 {
		msg := strings.TrimSpace(string(out))
		// 403 is what the identity middleware returns for a missing or unknown
		// credential; 401 comes from redeem. Both mean "this CLI is not enrolled
		// with that coordinator", which is the one error worth a hint.
		//
		// The hint must NOT suggest `pair --self`: that mints a code first, so
		// on an unenrolled CLI it hits this very error and the advice becomes
		// "run the command you just ran". Enrolling a first device is a
		// chicken-and-egg — minting needs a credential — so the only honest
		// advice is where to get a code from someone who has one.
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			// 401 is an AUTHENTICATION failure: this CLI has no usable
			// credential. The coordinator says why in WWW-Authenticate.
			hint := "   Get a pairing code from an already-enrolled device (`shabadoo pair`)\n" +
				"   or from the coordinator's log if it was started with --bootstrap, then:\n" +
				"     shabadoo pair --code <CODE> --coord " + c.coord
			if strings.Contains(resp.Header.Get("WWW-Authenticate"), `reason="expired"`) {
				hint = "   This CLI's token EXPIRED. Renew before expiry next time (`shabadoo renew`);\n" +
					"   an expired token cannot renew itself, so pair again:\n" +
					"     shabadoo pair --code <CODE> --coord " + c.coord
			}
			msg += "\n  (not enrolled with " + c.coord + ".\n" + hint + ")"

		case http.StatusForbidden:
			// 403 is an AUTHORIZATION failure: the credential is fine. Saying
			// "not enrolled" here would send someone to re-pair a working token.
			msg += "\n  (the token is valid but not permitted to do this — " +
				"a read-only device cannot drive a pane)"
		}
		return nil, fmt.Errorf("%s %s: %s", method, path, msg)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// pair
// ---------------------------------------------------------------------------

func runPair(args []string) {
	fset := flag.NewFlagSet("pair", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL (remembered after the first run)")
	label := fset.String("label", "", "name for the device being paired")
	self := fset.Bool("self", false, "redeem the code immediately and store the token for this CLI")
	code := fset.String("code", "", "redeem this existing code instead of minting one (bootstrap)")
	qr := fset.Bool("qr", false, "print a QR code of the pairing URL, to scan with a phone")
	scope := fset.String("scope", "", "`read` for a device that can watch but not drive a pane; "+
		"`recorder` for the wearable's phone app, which may only upload recordings")
	fset.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: shabadoo pair [flags]

Mints a single-use pairing code and prints the URL to open on the device being
enrolled. Codes expire after five minutes.

  shabadoo pair --label "Alex's iPhone"         # name the device you enrol
  shabadoo pair --self                          # enrol this CLI, store the token
  shabadoo pair --qr                            # print a QR to scan with a phone
  shabadoo pair --qr --scope read               # ...and it can watch, never type
  shabadoo pair --code ABC12345 --coord URL     # redeem a --bootstrap code

Minting requires an already-enrolled credential, which the first device on a
fresh coordinator does not have. That one is broken with --code, redeeming the
code `+"`hub --bootstrap`"+` printed to its log.

flags:
`)
		fset.PrintDefaults()
	}
	fset.Parse(args)

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}

	// --code is the bootstrap path: redeem a code somebody else minted, rather
	// than minting one. Without it, enrolling the FIRST device is impossible —
	// minting needs a credential, and getting a credential needs a mint. The
	// coordinator breaks that loop once with --bootstrap, printing a code to
	// its log; this is the other half of that escape hatch, and until it
	// existed the only way through was a hand-written curl.
	if *code != "" {
		name := *label
		if name == "" {
			name = "cli@" + hostLabel()
		}
		token, err := redeem(c, strings.ToUpper(strings.TrimSpace(*code)), name)
		if err != nil {
			fatalf("redeem: %v", err)
		}
		if err := writeAtomic(coordFile(), []byte(c.coord+"\n"), 0o644); err != nil {
			warnf("could not remember coordinator: %v", err)
		}
		if err := writeAtomic(tokenFile(), []byte(token+"\n"), 0o600); err != nil {
			fatalf("store token: %v", err)
		}
		fmt.Printf("paired %q — token stored in %s\n", name, tokenFile())
		return
	}

	// A code minted for somebody ELSE must carry a name. Without one the device
	// names itself, and the operator's device list — the list they revoke from —
	// fills up with whatever each client decided to call itself. --self is
	// exempt: it names itself cli@<host>, which is already the operator's own
	// machine.
	name := strings.TrimSpace(*label)
	if name == "" {
		if *self {
			name = "cli@" + hostLabel()
		} else {
			fatalf("--label is required: name the device you are enrolling, " +
				"e.g. --label \"Alex's iPhone\".\n" +
				"  It is what you will see in `shabadoo pair` output and have to " +
				"recognise when revoking.")
		}
	}

	body := map[string]any{"label": name}
	asked := ""
	if *scope != "" {
		if *scope != "read" && *scope != "recorder" {
			fatalf("--scope: `read` or `recorder` (omit it for full access)")
		}
		asked = *scope
		body["scope"] = asked
	}
	raw, err := c.do("POST", "/api/devices/code", body)
	if err != nil {
		fatalf("mint code: %v", err)
	}
	var minted struct {
		Code      string `json:"code"`
		ExpiresIn int    `json:"expires_in"`
		Scope     string `json:"scope"`
		Label     string `json:"label"`
	}
	if err := json.Unmarshal(raw, &minted); err != nil {
		fatalf("mint code: %s", raw)
	}

	// Remember the coordinator so later commands need no flag.
	if err := writeAtomic(coordFile(), []byte(c.coord+"\n"), 0o644); err != nil {
		warnf("could not remember coordinator: %v", err)
	}

	if *self {
		token, err := redeem(c, minted.Code, name)
		if err != nil {
			fatalf("redeem: %v", err)
		}
		if err := writeAtomic(tokenFile(), []byte(token+"\n"), 0o600); err != nil {
			fatalf("store token: %v", err)
		}
		fmt.Printf("paired %q — token stored in %s\n", name, tokenFile())
		return
	}

	// The code rides in the fragment so it is never sent to the server as part
	// of the request line: not in access logs, not in a Referer.
	// The label rides in the fragment alongside the code, so the device can show
	// "pairing as: Alex's iPhone" before the user confirms. It is display only —
	// the coordinator uses the label it recorded at mint time, so a tampered
	// fragment renames nothing.
	pairURL := fmt.Sprintf("%s/pair#code=%s", c.coord, minted.Code)
	if minted.Label != "" {
		// %20 for spaces, not "+". QueryEscape emits "+", which only means
		// "space" under the query-string convention — a client that percent-
		// decodes the fragment without knowing that convention reads a literal
		// plus. %20 decodes to a space under BOTH readings, so half the parsing
		// trap simply stops existing. (The other half — a label containing an
		// encoded & or = — is the client's to handle; see docs/mobile-client.md.)
		pairURL += "&label=" + strings.ReplaceAll(url.QueryEscape(minted.Label), "+", "%20")
	}

	if *qr {
		grid, err := Encode(pairURL)
		if err != nil {
			warnf("could not render a QR (%v) — use the URL below", err)
		} else {
			fmt.Print("\n" + RenderTerminal(grid))
		}
	}

	// Refuse to show a code with more access than was asked for. A coordinator
	// that predates unknown-scope refusal widens what it does not recognise.
	if !mintedScopeMatches(asked, minted.Scope) {
		fatalf("the coordinator minted scope %q when %q was asked for; not showing the code. "+
			"It is single use and expires in %ds unredeemed", minted.Scope, asked, minted.ExpiresIn)
	}

	fmt.Printf("device: %s\n", minted.Label)
	kind := "full access"
	switch minted.Scope {
	case "read":
		kind = "READ-ONLY — this device can watch but never type into a pane"
	case "recorder":
		kind = "RECORDER — uploads recordings only. Scan this in the Shaba Recorder app, " +
			"not with the Camera: a browser would use the code up"
	}
	fmt.Printf("scope: %s\n", kind)

	fmt.Printf(`pairing code: %s   (valid %ds, single use)

Open this on the device:
  %s

Or enter the code manually at %s/pair
`, minted.Code, minted.ExpiresIn, pairURL, c.coord)
	// A QR of that URL would be the nicer phone flow. It is deliberately absent:
	// encoding one needs a dependency or a few hundred lines of QR encoder, and
	// this project is stdlib-only. Left as a --qr flag to add if typing annoys.
}

func redeem(c *client, code, label string) (string, error) {
	raw, err := c.do("POST", "/api/devices/redeem", map[string]any{"code": code, "label": label})
	if err != nil {
		return "", err
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Token == "" {
		return "", fmt.Errorf("unexpected response: %s", raw)
	}
	return out.Token, nil
}

// resolveNode fills in --node when it was omitted.
//
// With one node connected there is nothing to choose, and making someone name
// it on every command is friction for the common self-hosted case. With
// several, it refuses: picking one would eventually type into the wrong
// machine's pane.
func resolveNode(c *client, flagVal string) (string, error) {
	if flagVal != "" {
		return flagVal, nil
	}
	raw, err := c.do("GET", "/api/sessions", nil)
	if err != nil {
		return "", err
	}
	var out struct {
		Nodes []struct {
			Node   string `json:"node"`
			Online bool   `json:"online"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	var online []string
	for _, n := range out.Nodes {
		if n.Online {
			online = append(online, n.Node)
		}
	}
	switch len(online) {
	case 1:
		return online[0], nil
	case 0:
		return "", fmt.Errorf("no agents are connected")
	default:
		sort.Strings(online)
		return "", fmt.Errorf("several nodes connected (%s) — pass --node", strings.Join(online, ", "))
	}
}

// ---------------------------------------------------------------------------
// sessions / folders / open
// ---------------------------------------------------------------------------

type cliSession struct {
	Alias       string `json:"alias"`
	Window      string `json:"window"`
	CWD         string `json:"cwd"`
	Status      string `json:"status"`
	Command     string `json:"command"`
	InputState  string `json:"input_state"`
	Pending     int    `json:"pending"`
	Note        string `json:"note"`
	Project     string `json:"project"`
	Description string `json:"description"`

	MissionStatus  string `json:"mission_status"`
	MissionNow     string `json:"mission_now"`
	MissionBlocked string `json:"mission_blocked"`
	MissionUpdated string `json:"mission_updated"`
	// MissionWaiting is the owner-tagged blocker list. `blockers` read four
	// mechanical states and never this, so a fleet with forty human-owned rows
	// standing across fifteen projects answered "nothing is stuck".
	MissionWaiting []cliWait `json:"mission_waiting"`
	MissionDropped int       `json:"mission_dropped"`
	Asking         string    `json:"asking"`
	ToolsStale     bool      `json:"tools_stale"`

	// SessionID, Kind and Name are what a sweep needs and a listing does not.
	// Name is the RAW tmux window name, which is the unambiguous thing to hand
	// back as a target — an alias resolves by substring and a window index is
	// positional, and both have killed the wrong session here.
	SessionID string `json:"session_id"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`

	TmuxSession string `json:"tmux_session"`
	Index       int    `json:"index"`
}

// cliWait is one `## Waiting on` row as the coordinator serves it.
type cliWait struct {
	Owner     string `json:"owner"`
	Item      string `json:"item"`
	Truncated bool   `json:"truncated"`
	Since     int64  `json:"since"`
}

// pane is one addressed window: everything a write needs to name it.
type pane struct {
	node    string
	session string
	window  int
	alias   string
}

func (p pane) String() string {
	return fmt.Sprintf("%s (%s:%d%s)", p.alias, p.session, p.window, nodeSuffix(p.node))
}

// fetchSessions returns every node's windows.
// hubVersion reports the coordinator's own build, or "" if it does not say.
func hubVersion(c *client) string {
	raw, err := c.do("GET", "/api/sessions", nil)
	if err != nil {
		return ""
	}
	var out struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &out) != nil {
		return ""
	}
	return out.Version
}

func fetchSessions(c *client) ([]cliNode, error) {
	raw, err := c.do("GET", "/api/sessions", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Nodes []cliNode `json:"nodes"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	return out.Nodes, nil
}

type cliNode struct {
	Node   string `json:"node"`
	Online bool   `json:"online"`
	// PayloadKnown separates "config is current" from "could not check" — a
	// node that cannot look must not render as one that looked and found
	// nothing.
	PayloadKnown      bool     `json:"payload_known"`
	PayloadPending    int      `json:"payload_pending"`
	PayloadLocalNewer int      `json:"payload_local_newer"`
	PayloadDrift      []string `json:"payload_drift"`
	Version           string   `json:"version"`
	// Capabilities is what this host can do — a curated toolchain vocabulary,
	// detected. Reported since the day capabilities shipped and rendered by
	// NOTHING until now, which is the third measured-and-discarded value found
	// in one day, after `acked_at` and the resolved rows.
	Capabilities []string     `json:"capabilities"`
	CapsKnown    bool         `json:"capabilities_known"`
	Sessions     []cliSession `json:"sessions"`
}

// distinctCaps is what THIS node has that the others do not.
//
// The difference, never the list. Each node reports a dozen or more
// capabilities and most are shared — `git`, `docker`, `java` — so printing them
// all is noise that buries the one line that answers the question actually
// being asked: **the same project runs on two hosts; which one do I want.**
// mac having `apple-toolchain` and wsl having `erlang` IS that answer.
//
// A node that could not establish its capabilities contributes nothing rather
// than an empty set, because "reports none" and "could not look" must not read
// alike — the same rule `capabilities_known` exists to enforce one layer down.
func distinctCaps(n cliNode, all []cliNode) []string {
	if !n.CapsKnown {
		return nil
	}
	elsewhere := map[string]bool{}
	for _, other := range all {
		if other.Node == n.Node {
			continue
		}
		// A peer that could not establish its own capabilities makes the
		// SUBTRACTION unreliable, not just its own row. Skipping it here would
		// treat every capability it has as absent, so a tool both hosts hold
		// would be reported as distinguishing this one — unknown rendered as
		// absent, in the function written to keep them apart. Caught by a test
		// asserting exactly that, minutes after the code was written.
		//
		// So the whole comparison is abandoned rather than answered wrongly.
		// "Which host should I pick" deserves no answer over a bad one.
		if !other.CapsKnown {
			return nil
		}
		for _, c := range other.Capabilities {
			elsewhere[c] = true
		}
	}
	var out []string
	for _, c := range n.Capabilities {
		if !elsewhere[c] {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}

// nameAndFlags pulls a leading positional NAME out of an argument list and
// parses the rest as flags.
//
// Go's flag package stops at the first non-flag argument, so `tail homelab
// --lines 200` parses NOTHING after "homelab" — the flags end up in the name
// and the error message reads "no session matching \"homelab --lines 200\"".
// Both orders have to work; the operator does not know where the parser stops.
func nameAndFlags(fset *flag.FlagSet, args []string) string {
	if pos := argsAndFlags(fset, args); len(pos) > 0 {
		return pos[0]
	}
	return ""
}

// argsAndFlags is nameAndFlags for a command taking several positionals, and
// tolerates flags anywhere among them.
//
// `upgrade mac --version probe1` parsed as three NODE NAMES and reported
// `node "--version" is not connected`, because flag.Parse stops dead at the
// first non-flag argument. Anything that takes a list has the same problem.
func argsAndFlags(fset *flag.FlagSet, args []string) []string {
	var positional []string
	for {
		fset.Parse(args)
		rest := fset.Args()
		if len(rest) == 0 {
			return positional
		}
		positional = append(positional, rest[0])
		args = rest[1:]
	}
}

// resolvePane turns what the operator typed into one window.
//
// Two ways to say it, because they suit different moments: `--window 7` when
// you already have the number in front of you, and a NAME when you do not —
// which is most of the time, since window indices shift as sessions come and
// go and nobody remembers them.
//
// Name matching follows the folder rule exactly: exact match first, then
// substring, and an ambiguous match is an error rather than a guess. Guessing
// here types into the wrong project's Claude session.
func resolvePane(c *client, nodeFlag, sessionFlag string, windowFlag int, name string) (pane, error) {
	if windowFlag >= 0 {
		target, err := resolveNode(c, nodeFlag)
		if err != nil {
			return pane{}, err
		}
		return pane{node: target, session: sessionFlag, window: windowFlag,
			alias: fmt.Sprintf("%s:%d", sessionFlag, windowFlag)}, nil
	}
	if name == "" {
		return pane{}, fmt.Errorf("name a session, or give --window N — see `shabadoo sessions`")
	}

	nodes, err := fetchSessions(c)
	if err != nil {
		return pane{}, err
	}
	return matchPane(nodes, nodeFlag, name)
}

// matchPane is resolvePane's rule, split out so it is testable without a
// coordinator: the matching is the part that can be wrong, and the fetch is not.
func matchPane(nodes []cliNode, nodeFlag, name string) (pane, error) {
	var exact, partial []pane
	for _, n := range nodes {
		if nodeFlag != "" && n.Node != nodeFlag {
			continue
		}
		for _, s := range n.Sessions {
			p := pane{node: n.Node, session: s.TmuxSession, window: s.Index, alias: s.Alias}
			switch {
			case s.Alias == name:
				exact = append(exact, p)
			// Substring on the alias and on the FOLDER NAME — not the whole
			// path. Matching the full path means "home" hits every session on
			// a Linux host through /home/<user>/…, which turns a useful
			// shorthand into a permanent ambiguity error.
			case strings.Contains(s.Alias, name) || strings.Contains(filepath.Base(s.CWD), name):
				partial = append(partial, p)
			}
		}
	}
	matches := exact
	if len(matches) == 0 {
		matches = partial
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return pane{}, fmt.Errorf("no session matching %q — try `shabadoo sessions`", name)
	default:
		var lines []string
		for _, m := range matches {
			lines = append(lines, m.String())
		}
		sort.Strings(lines)
		return pane{}, fmt.Errorf("%q is ambiguous:\n  %s", name, strings.Join(lines, "\n  "))
	}
}

func runSessions(args []string) {
	fset := flag.NewFlagSet("sessions", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	fset.Parse(args)

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	nodes, err := fetchSessions(c)
	if err != nil {
		fatalf("%v", err)
	}

	waiting := 0
	stale := 0
	// Which folders will come back on their own. "Will this session survive a
	// reboot" was answerable only by opening a second file on the right machine,
	// and getting it wrong is expensive in both directions: closing one you
	// believed was listed loses it, and closing one you believed was ephemeral
	// leaves the watchdog reopening it every ten minutes.
	//
	// Joined CLIENT-SIDE from /api/folders rather than added to the agent's
	// report. The report is decoded with DisallowUnknownFields, so a new field
	// there is a protocol change requiring the coordinator to ship first — real
	// cost, for a marker that is one extra GET against data already served.
	boot := bootFolders(c, nodes)
	for _, n := range nodes {
		state := "offline"
		if n.Online {
			state = "online"
		}
		cfg := ""
		if n.Online && n.PayloadKnown && n.PayloadPending > 0 {
			// The binary was upgraded and the config step never ran there, so
			// this node is running current code against stale guidance.
			// Named, not counted. A number here stood for months while the
			// file behind it was months stale, and nobody looked because
			// nothing said which file it was.
			cfg = payloadAdvice(n.PayloadPending, n.PayloadLocalNewer)
			if len(n.PayloadDrift) > 0 {
				more := ""
				if n.PayloadPending > len(n.PayloadDrift) {
					more = fmt.Sprintf(" +%d more", n.PayloadPending-len(n.PayloadDrift))
				}
				cfg += ": " + strings.Join(n.PayloadDrift, ", ") + more
			}
		}
		fmt.Printf("%s (%s, %d session%s%s)\n",
			n.Node, state, len(n.Sessions), plural(len(n.Sessions)), cfg)
		for _, s := range n.Sessions {
			mark := " "
			// `*` says this folder is in the boot list, `!` says somebody is
			// waiting. `!` wins the single column when both are true: one is a
			// standing fact about configuration, the other is a machine halted
			// until a human answers.
			if boot[n.Node+"\x00"+resolve(s.CWD)] {
				mark = "*"
			}
			// Only for a node that is actually connected: an offline node's
			// sessions are its last reported view, so one frozen at a dialog
			// would be marked as waiting forever with no way to answer it.
			if s.InputState == "dialog" && n.Online {
				mark = "!" // waiting on a prompt — the only row that needs a human
				waiting++
			}
			mail := ""
			if s.Pending > 0 {
				mail = fmt.Sprintf("  %d unread", s.Pending)
			}
			if s.ToolsStale {
				// Not a `!`: this session is not waiting on anybody and needs
				// nothing answered. It simply cannot see tools added since it
				// started, which is a different kind of attention.
				mail += "  ~stale tools"
				stale++
			}
			fmt.Printf("  %s %-28s %-10s %-8s %s%s\n", mark, s.Alias, s.Window, s.Status, s.CWD, mail)
			// The session's own words go on their own line: they are prose, and
			// squeezing them into a column would truncate the useful half.
			if s.Note != "" {
				fmt.Printf("      ↳ %s\n", s.Note)
			}
			// The question, when one is waiting. `sessions` already points at
			// `tail` before `keys`; this often makes the round trip
			// unnecessary.
			if s.Asking != "" {
				fmt.Printf("      ? %s\n", s.Asking)
			}
		}
	}
	fmt.Printf("\n  * reopens at boot    ! waiting on a prompt\n")
	// The address, printed where somebody is already looking. A session that
	// wants to point a human at a pane had to be told the URL BY that human,
	// which is the wrong direction for the one fact this program is certain of.
	fmt.Printf("  %s\n", c.coord)

	if stale > 0 {
		// Measured and rendered nowhere is how `acked_at` sat unread in the
		// deliveries table from the beginning: the number existed, went out over
		// the API, and stopped there. A count nobody can see does not tell
		// anybody to recycle a window.
		subject := "session cannot see tools"
		if stale != 1 {
			subject = "sessions cannot see tools"
		}
		// The remedy has to restart the PROCESS. `shabadoo mcp` is launched by
		// the session and lives as long as it does, so clearing context leaves
		// the same child — and the same tool list — in place. Naming /clear here
		// would be advice that runs cleanly and fixes nothing.
		fmt.Printf("\n~ %d %s added since they started\n"+
			"    a session's MCP tool surface is fixed when the session starts, so\n"+
			"    `upgrade` never reaches one already running. Restarting the window\n"+
			"    is the fix; clearing context is not, since the MCP child survives it.\n"+
			"    shabadoo kill NAME && shabadoo open NAME\n",
			stale, subject)
	}
	if waiting > 0 {
		// Read before answering: `tail` first, deliberately. Sending Enter to a
		// prompt you have not seen is how "yes" reaches a question that was
		// asking about deleting something.
		fmt.Printf("\n! %d session%s waiting on a prompt\n"+
			"    shabadoo tail NAME     # see what it is asking\n"+
			"    shabadoo keys --window W Enter\n",
			waiting, plural(waiting))
	}
}

// bootFolders is the set of (node, resolved path) that boot will reopen.
//
// Resolved through symlinks on both sides, for the reason /api/folders already
// does it: the boot list holds the path somebody typed while tmux reports a
// resolved one, so a raw string match shows a listed folder as unlisted — the
// same defect that invites a duplicate window.
//
// A node whose folder list cannot be read contributes NOTHING rather than an
// empty set for the fleet: a marker missing from one node's rows must not be
// read as "that node has no boot folders".
func bootFolders(c *client, nodes []cliNode) map[string]bool {
	out := map[string]bool{}
	for _, n := range nodes {
		if !n.Online {
			continue // its agent cannot answer; absent, not empty
		}
		// Bounded, because this is a MARKER. The coordinator proxies `folders`
		// to the agent under a 30s callTimeout, so one node that accepts the
		// call and never answers costs half a minute — measured at 30,139ms for
		// mac against 996ms for wsl, which is the whole of `shabadoo sessions`
		// taking 31s while /api/sessions returns in 138ms.
		//
		// Phase 8 justified this join as "one extra GET against data already
		// served". Thirty seconds is not that, and the marker is worth less than
		// the listing it delays. A node that cannot answer quickly contributes
		// nothing, which is already what an error does here: absent, not empty.
		list, err := fetchFoldersWithin(c, n.Node, bootMarkerBudget)
		if err != nil {
			continue
		}
		for _, f := range list {
			if f.Source == "configured" {
				out[n.Node+"\x00"+resolve(f.Path)] = true
			}
		}
	}
	return out
}

func runFolders(args []string) {
	fset := flag.NewFlagSet("folders", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	node := fset.String("node", "", "node to list folders on")
	fset.Parse(args)

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	target, err := resolveNode(c, *node)
	if err != nil {
		fatalf("%v", err)
	}
	list, err := fetchFolders(c, target)
	if err != nil {
		fatalf("%v", err)
	}
	for _, f := range list {
		mark := " "
		if f.Open {
			mark = "*" // already has a window; opening again would duplicate it
		}
		fmt.Printf(" %s %-10s %s\n", mark, f.Source, f.Path)
	}
}

type cliFolder struct {
	Path   string `json:"path"`
	Name   string `json:"name"`
	Source string `json:"source"`
	Open   bool   `json:"open"`
}

// bootMarkerBudget is how long the `*` marker is worth waiting for, per node.
//
// Deliberately far below the coordinator's 30s call timeout: this decorates a
// listing that has already been fetched, and a decoration must never dominate
// the thing it decorates.
const bootMarkerBudget = 3 * time.Second

// fetchFoldersWithin is fetchFolders with a client-side deadline.
func fetchFoldersWithin(c *client, node string, d time.Duration) ([]cliFolder, error) {
	type result struct {
		list []cliFolder
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		l, e := fetchFolders(c, node)
		ch <- result{l, e}
	}()
	select {
	case r := <-ch:
		return r.list, r.err
	case <-time.After(d):
		return nil, fmt.Errorf("%s did not answer within %s", node, d)
	}
}

func fetchFolders(c *client, node string) ([]cliFolder, error) {
	raw, err := c.do("GET", "/api/folders?node="+url.QueryEscape(node), nil)
	if err != nil {
		return nil, err
	}
	var list []cliFolder
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	return list, nil
}

func runOpen(args []string) {
	fset := flag.NewFlagSet("open", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	node := fset.String("node", "", "node to open the session on")
	fset.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: shabadoo open [--node NODE] <folder>

Starts a Claude session in a folder on a node. The folder may be an absolute
path or a unique substring of one this node knows (see `+"`shabadoo folders`"+`).

flags:
`)
		fset.PrintDefaults()
	}
	fset.Parse(args)

	if fset.NArg() != 1 {
		fset.Usage()
		os.Exit(2)
	}
	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}

	target, err := resolveNode(c, *node)
	if err != nil {
		fatalf("%v", err)
	}
	path, err := resolveFolder(c, target, fset.Arg(0))
	if err != nil {
		fatalf("%v", err)
	}
	if _, err := c.do("POST", "/api/open", map[string]any{"node": target, "path": path}); err != nil {
		fatalf("open: %v", err)
	}
	fmt.Printf("opened %s%s\n", path, nodeSuffix(target))
	waitForSession(c, target, path)
	warnIfNameNowAmbiguous(c, target, path)
}

// warnIfNameNowAmbiguous says so at the moment a name stops being unique.
//
// Opening a project that already runs on another node makes the bare name
// ambiguous cluster-wide, and every addressing command then refuses it — which
// is right, but the refusal arrives later, from an unrelated command, long
// after the thing that caused it. Reported by a node that opened a project,
// had the next `tail` refuse, and had to work out why.
//
// The information is known at the moment of the open and free here, since the
// session list is one request. Report where the fact is established, not where
// the symptom appears.
func warnIfNameNowAmbiguous(c *client, node, path string) {
	base := path
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	if base == "" {
		return
	}
	nodes, err := fetchSessions(c)
	if err != nil {
		return // a missing warning is not worth failing an open that succeeded
	}
	var elsewhere []string
	for _, n := range nodes {
		if n.Node == node {
			continue
		}
		for _, sn := range n.Sessions {
			if strings.EqualFold(sn.Project, base) {
				elsewhere = append(elsewhere, sn.Alias+" on "+n.Node)
			}
		}
	}
	if len(elsewhere) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr,
		"\nnote: %q now names more than one session, so the bare name will be refused.\n"+
			"      also running: %s\n"+
			"      address this one as %s-%s\n",
		base, strings.Join(elsewhere, ", "), base, node)
}

// resolveFolder turns what someone typed into a path the node knows.
//
// An absolute path is taken as given — the caller may be opening something with
// no history. Anything else is matched against the node's folder list, and an
// ambiguous match is an error rather than a guess: opening a session in the
// wrong project is not something to be casual about.
func resolveFolder(c *client, node, want string) (string, error) {
	if strings.HasPrefix(want, "/") {
		return want, nil
	}
	list, err := fetchFolders(c, node)
	if err != nil {
		return "", err
	}
	var exact, partial []string
	for _, f := range list {
		if f.Name == want {
			exact = append(exact, f.Path)
		} else if strings.Contains(f.Path, want) {
			partial = append(partial, f.Path)
		}
	}
	matches := exact
	if len(matches) == 0 {
		matches = partial
	}
	sort.Strings(matches)

	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return "", fmt.Errorf("no folder matching %q%s — try `shabadoo folders`", want, nodeSuffix(node))
	default:
		return "", fmt.Errorf("%q is ambiguous:\n  %s", want, strings.Join(matches, "\n  "))
	}
}

// ---------------------------------------------------------------------------
// send / keys
// ---------------------------------------------------------------------------

func runSend(args []string) {
	fset := flag.NewFlagSet("send", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	node := fset.String("node", "", "node owning the pane")
	session := fset.String("session", "claude", "tmux session")
	window := fset.Int("window", -1, "tmux window index")
	pane := fset.String("pane", "", "session name, instead of --window")
	noEnter := fset.Bool("no-enter", false, "type the text but do not submit it")
	fset.Parse(args)

	if (*window < 0 && *pane == "") || fset.NArg() == 0 {
		fmt.Fprintln(os.Stderr,
			"usage: shabadoo send --pane NAME|--window N [--node NODE] <text>")
		os.Exit(2)
	}
	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	// By name as well as by index. The index form stays because it is what you
	// have in front of you when reading `sessions`, but a name is what survives
	// a window being opened or closed in between.
	p, err := resolvePane(c, *node, *session, *window, *pane)
	if err != nil {
		fatalf("%v", err)
	}
	text := strings.Join(fset.Args(), " ")
	_, err = c.do("POST", "/api/send", map[string]any{
		"node": p.node, "session": p.session, "window": p.window,
		"text": text, "enter": !*noEnter,
	})
	if err != nil {
		fatalf("send: %v", err)
	}
	fmt.Printf("sent to %s\n", p)
}

func runKeys(args []string) {
	fset := flag.NewFlagSet("keys", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	node := fset.String("node", "", "node owning the pane")
	session := fset.String("session", "claude", "tmux session")
	window := fset.Int("window", -1, "tmux window index")
	pane := fset.String("pane", "", "session name, instead of --window")
	fset.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: shabadoo keys --pane NAME|--window N [--node NODE] <key>...

Sends raw keypresses — how a dialog gets answered, since text typed into a
modal is swallowed. Keys are tmux key names: Enter, Escape, Up, Down, 1, y.

  shabadoo keys --pane homelab Enter    # accept the highlighted option
  shabadoo keys --window 3 2 Enter      # choose option 2

flags:
`)
		fset.PrintDefaults()
	}
	fset.Parse(args)

	if (*window < 0 && *pane == "") || fset.NArg() == 0 {
		fset.Usage()
		os.Exit(2)
	}
	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	p, err := resolvePane(c, *node, *session, *window, *pane)
	if err != nil {
		fatalf("%v", err)
	}
	_, err = c.do("POST", "/api/keys", map[string]any{
		"node": p.node, "session": p.session, "window": p.window, "keys": fset.Args(),
	})
	if err != nil {
		fatalf("keys: %v", err)
	}
	fmt.Printf("sent %s to %s\n", strings.Join(fset.Args(), " "), p)
}

func nodeSuffix(node string) string {
	if node == "" {
		return ""
	}
	return " on " + node
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func warnf(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "shabadoo: "+format+"\n", a...)
}

// runRenew slides this CLI's own device token forward. Without it the 90-day
// TTL has exactly one recovery path — restarting the coordinator with
// --bootstrap — which is a trip to a terminal, and impossible from the phone
// that just expired.
func runRenew(args []string) {
	fset := flag.NewFlagSet("renew", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL (remembered after pairing)")
	fset.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: shabadoo renew [--coord URL]

Extends this machine's device token by a full term. The token itself does NOT
change, so nothing needs re-pairing.

Renew while the token still works: an expired one cannot renew itself, and
recovering from that means re-running the coordinator with --bootstrap.

flags:
`)
		fset.PrintDefaults()
	}
	fset.Parse(args)

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	raw, err := c.do("POST", "/api/devices/renew", map[string]any{})
	if err != nil {
		fatalf("renew: %v", err)
	}
	var out struct {
		Expires int64  `json:"expires"`
		Label   string `json:"label"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		fatalf("renew: %s", raw)
	}
	exp := time.Unix(out.Expires, 0)
	fmt.Printf("renewed %q — valid until %s (%d days)\n",
		out.Label, exp.Format("2006-01-02"), int(time.Until(exp).Hours()/24))
}

// ---------------------------------------------------------------------------
// read commands
// ---------------------------------------------------------------------------
//
// The CLI could drive a pane before it could look at one, which made the
// natural sequence impossible from a terminal: see that something is waiting,
// read what it is asking, answer it. Only the first and last steps existed, and
// answering a prompt you have not read is how "yes" reaches a question about
// deleting something.

func runTail(args []string) {
	fset := flag.NewFlagSet("tail", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	node := fset.String("node", "", "node owning the pane")
	session := fset.String("session", "claude", "tmux session (with --window)")
	window := fset.Int("window", -1, "tmux window index")
	lines := fset.Int("lines", 40, "how many lines to print, from the bottom")
	scrollback := fset.Int("scrollback", 0, "extra history to fetch above the visible pane")
	color := fset.Bool("color", false, "keep the pane's ANSI colour")
	fset.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: shabadoo tail [NAME] [--window N] [--node NODE]

Prints what is on a pane right now — the terminal's answer to "what is it
asking?", and the step that belongs between `+"`shabadoo sessions`"+` showing a
session waiting and `+"`shabadoo keys`"+` answering it.

  shabadoo tail homelab            # by name: exact, then substring
  shabadoo tail --window 7         # by index, when you already have it
  shabadoo tail homelab --lines 200        # last 200 lines
  shabadoo tail homelab --scrollback 500   # reach further back than the screen

flags:
`)
		fset.PrintDefaults()
	}
	name := nameAndFlags(fset, args)

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	p, err := resolvePane(c, *node, *session, *window, name)
	if err != nil {
		fatalf("%v", err)
	}
	q := url.Values{
		"node": {p.node}, "session": {p.session},
		"window": {strconv.Itoa(p.window)}, "lines": {strconv.Itoa(*scrollback)},
	}
	if *color {
		q.Set("color", "1")
	}
	raw, err := c.do("GET", "/api/capture?"+q.Encode(), nil)
	if err != nil {
		fatalf("capture: %v", err)
	}
	// The endpoint answers with text, not JSON — it is a pane's bytes.
	//
	// `lines` here means what it means in tail(1): the last N. The endpoint's
	// own `lines` is scrollback DEPTH (how far above the visible pane to
	// capture), which is the right knob for the dashboard's viewer and the
	// wrong one for a command called tail — `tail --lines 4` returning a full
	// screen would be a plain lie. So depth is `--scrollback` and the trim
	// happens here.
	out := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	// Trailing blank lines are the unused bottom of the pane; keeping them
	// would spend the whole budget on whitespace.
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	if *lines > 0 && len(out) > *lines {
		out = out[len(out)-*lines:]
	}
	fmt.Println(strings.Join(out, "\n"))
}

func runAudit(args []string) {
	fset := flag.NewFlagSet("audit", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	limit := fset.Int("limit", 40, "how many entries, newest first")
	fset.Parse(args)

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	raw, err := c.do("GET", "/api/audit?limit="+strconv.Itoa(*limit), nil)
	if err != nil {
		fatalf("audit: %v", err)
	}
	var out struct {
		Entries []struct {
			At     int64  `json:"at"`
			Actor  string `json:"actor"`
			Action string `json:"action"`
			Target string `json:"target"`
			Detail string `json:"detail"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		fatalf("decode: %v", err)
	}
	// Oldest first: a log read in a terminal scrolls, and the newest line
	// should end up next to the prompt rather than off the top of the screen.
	for i := len(out.Entries) - 1; i >= 0; i-- {
		e := out.Entries[i]
		fmt.Printf("%s  %-28s %-14s %-22s %s\n",
			time.Unix(e.At, 0).Format("01-02 15:04:05"),
			trunc(e.Actor, 28), e.Action, trunc(e.Target, 22), e.Detail)
	}
	if len(out.Entries) == 0 {
		fmt.Println("(nothing recorded yet)")
	}
}

func runMail(args []string) {
	fset := flag.NewFlagSet("mail", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	limit := fset.Int("limit", 30, "how many messages")
	session := fset.String("session", "", "one session's thread, instead of the last 24h")
	fset.Parse(args)

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	q := url.Values{"limit": {strconv.Itoa(*limit)}}
	if *session != "" {
		q.Set("session", *session)
	}
	raw, err := c.do("GET", "/api/messages?"+q.Encode(), nil)
	if err != nil {
		fatalf("mail: %v", err)
	}
	var out struct {
		Messages []struct {
			FromSession string `json:"from_session"`
			ToSession   string `json:"to_session"`
			Topic       string `json:"topic"`
			Title       string `json:"title"`
			Body        string `json:"body"`
			CreatedAt   int64  `json:"created_at"`
			Recipients  int    `json:"recipients"`
			Acked       int    `json:"acked"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		fatalf("decode: %v", err)
	}
	for i := len(out.Messages) - 1; i >= 0; i-- {
		m := out.Messages[i]
		to := m.ToSession
		if to == "" {
			to = "#" + m.Topic
			if m.Topic == "" {
				to = "everyone"
			}
		}
		// Whether the recipient has drained it.
		//
		// Every message says which it is, including the ones that landed.
		// Marking only the exceptions looked tidier and was worse: an unmarked
		// line is then ambiguous between "picked up" and "this build does not
		// report it", and the first person to read it asked exactly that.
		ack := ""
		switch {
		case m.Recipients == 0:
			ack = "  [no recipient]"
		case m.Recipients > 1:
			ack = fmt.Sprintf("  [%d/%d drained]", m.Acked, m.Recipients)
		case m.Acked > 0:
			ack = "  [drained]"
		default:
			ack = "  [WAITING]"
		}
		fmt.Printf("%s  %s → %s%s\n", time.Unix(m.CreatedAt, 0).Format("01-02 15:04"),
			shortSession(m.FromSession), shortSession(to), ack)
		if m.Title != "" {
			fmt.Printf("    %s\n", m.Title)
		}
		// One line of body. The full text is what the recipient drains; this is
		// a listing, and a wall of wrapped prose would bury the next message.
		fmt.Printf("    %s\n", trunc(strings.Join(strings.Fields(m.Body), " "), 100))
	}
	if len(out.Messages) == 0 {
		fmt.Println("(no messages)")
	}
}

func runDevices(args []string) {
	fset := flag.NewFlagSet("devices", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	fset.Parse(args)

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	raw, err := c.do("GET", "/api/devices", nil)
	if err != nil {
		fatalf("devices: %v", err)
	}
	var out struct {
		Devices []struct {
			ID      string    `json:"ID"`
			Label   string    `json:"Label"`
			Scope   string    `json:"Scope"`
			Expires time.Time `json:"Expires"`
			Push    bool      `json:"push"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		fatalf("decode: %v", err)
	}
	now := time.Now()
	for _, d := range out.Devices {
		scope := d.Scope
		if scope == "" {
			scope = "full"
		}
		push := ""
		if d.Push {
			push = "  push"
		}
		// Days remaining rather than a date: the question anyone asks of a
		// 90-day credential is "how long have I got", not "when was it minted".
		fmt.Printf("%-32s %-5s %3.0fd  %s%s\n", trunc(d.Label, 32), scope,
			d.Expires.Sub(now).Hours()/24, shortID(d.ID), push)
	}
	if len(out.Devices) == 0 {
		fmt.Println("(no devices enrolled)")
	}
}

func runCommand(args []string) {
	fset := flag.NewFlagSet("command", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	node := fset.String("node", "", "node owning the pane")
	session := fset.String("session", "claude", "tmux session (with --window)")
	window := fset.Int("window", -1, "tmux window index")
	pane := fset.String("pane", "", "session name, instead of --window")
	fset.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: shabadoo command --pane NAME|--window N <slash-command>

Clears the input line, types a slash command and submits it.

  shabadoo command --pane homelab /clear
  shabadoo command --pane homelab /remote-control

flags:
`)
		fset.PrintDefaults()
	}
	fset.Parse(args)
	if fset.NArg() == 0 {
		fset.Usage()
		os.Exit(2)
	}

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	p, err := resolvePane(c, *node, *session, *window, *pane)
	if err != nil {
		fatalf("%v", err)
	}
	cmd := strings.Join(fset.Args(), " ")
	if _, err := c.do("POST", "/api/command", map[string]any{
		"node": p.node, "session": p.session, "window": p.window, "command": cmd,
	}); err != nil {
		fatalf("command: %v", err)
	}
	fmt.Printf("ran %s in %s\n", cmd, p)
}

func runKill(args []string) {
	fset := flag.NewFlagSet("kill", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	node := fset.String("node", "", "node owning the pane")
	session := fset.String("session", "claude", "tmux session (with --window)")
	window := fset.Int("window", -1, "tmux window index")
	yes := fset.Bool("yes", false, "skip the confirmation")
	name := nameAndFlags(fset, args)

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	p, err := resolvePane(c, *node, *session, *window, name)
	if err != nil {
		fatalf("%v", err)
	}
	// Killing a window ends whatever that Claude session was in the middle of,
	// and by NAME it is one substring away from ending the wrong one. The
	// dashboard has a visible row to click; a terminal has only what was typed.
	if !*yes {
		fmt.Printf("kill %s? [y/N] ", p)
		var answer string
		fmt.Scanln(&answer)
		if !strings.HasPrefix(strings.ToLower(answer), "y") {
			fmt.Println("cancelled")
			return
		}
	}
	if _, err := c.do("POST", "/api/kill", map[string]any{
		"node": p.node, "session": p.session, "window": p.window,
	}); err != nil {
		fatalf("kill: %v", err)
	}
	fmt.Printf("killed %s\n", p)
}

// runRestart restarts a session in place: same folder, conversation resumed.
//
// It goes through the COORDINATOR rather than the local launcher, and that is
// the whole point rather than an implementation detail. `shabadoo win reopen`
// kills the window and then relaunches from the same process, so running it
// inside the pane it kills leaves a closed session instead of a restarted one —
// a session cannot restart itself that way. The agent is a separate process
// outside every pane, so the kill is survivable and a session CAN ask for its
// own restart.
func runRestart(args []string) {
	fset := flag.NewFlagSet("restart", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	node := fset.String("node", "", "node owning the pane")
	allIdle := fset.Bool("all-idle", false, "restart every session that is not mid-work")
	force := fset.Bool("force", false, "restart even when a pane is busy or at a prompt")
	includeCore := fset.Bool("include-core", false, "also restart each node's core session")
	yes := fset.Bool("yes", false, "skip the confirmation")
	name := nameAndFlags(fset, args)

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	if *allIdle {
		restartAllIdle(c, *node, *force, *includeCore, *yes)
		return
	}
	if name == "" {
		fatalf("usage: shabadoo restart <name>   |   shabadoo restart --all-idle")
	}
	nodes, err := fetchSessions(c)
	if err != nil {
		fatalf("%v", err)
	}
	target, raw, err := restartTarget(nodes, *node, name)
	if err != nil {
		fatalf("%v", err)
	}
	status, reason, err := restartOne(c, target, raw, *force)
	if err != nil {
		fatalf("restart: %v", err)
	}
	switch status {
	case restartDone:
		fmt.Printf("restarted %s\n", raw)
	case restartSkipped:
		fmt.Printf("skipped %s: %s\n", raw, reason)
		fmt.Println("  --force restarts anyway; anything not yet submitted is lost")
	default:
		// Never claim an outcome here. It may well have restarted.
		fmt.Printf("%s: %s\n", raw, reason)
	}
}

// restartTarget resolves a name to (node, raw window name).
//
// It reuses matchPane rather than matching again, because a second copy of the
// resolution rule is a second thing that can disagree — and then hands back the
// RAW window name rather than the alias: the agent resolves what it is given,
// and an alias resolves by substring while a raw name matches exactly.
func restartTarget(nodes []cliNode, nodeFlag, name string) (string, string, error) {
	p, err := matchPane(nodes, nodeFlag, name)
	if err != nil {
		return "", "", err
	}
	for _, n := range nodes {
		if n.Node != p.node {
			continue
		}
		for _, s := range n.Sessions {
			if s.Index == p.window && s.TmuxSession == p.session {
				return p.node, s.Name, nil
			}
		}
	}
	return "", "", fmt.Errorf("resolved %s but its window name is not in the listing", p)
}

// Restart outcomes. Three, not two, and the third is the point.
const (
	restartDone    = "restarted"
	restartSkipped = "skipped"
	restartUnknown = "unknown"
)

func restartOne(c *client, node, raw string, force bool) (string, string, error) {
	body := map[string]any{"node": node, "name": raw}
	if force {
		body["force"] = true
	}
	out, err := c.do("POST", "/api/restart", body)
	if err != nil {
		return restartUnknown, "", err
	}
	return decodeRestart(out)
}

// decodeRestart reads the agent's answer, and refuses to invent one.
//
// The first version collapsed an unreadable reply into "skipped", and that was
// wrong in the most expensive direction available: the coordinator's generic
// write proxy discarded the agent's result and answered 204, so EVERY restart
// came back undecodable — and the CLI reported a session as skipped seconds
// after successfully restarting it. `--all-idle` would have restarted the whole
// fleet while printing "skipped" for every one.
//
// Measured, not reasoned: the restarted pane's process was 20 seconds old
// against its neighbour's 119,482.
//
// So an unreadable answer is UNKNOWN. It is the same rule this codebase applies
// to broadcast recipients, tool staleness and payload drift — a component that
// could not see must not report what it would have seen.
func decodeRestart(out []byte) (string, string, error) {
	var r struct {
		Restarted *bool  `json:"restarted"`
		Reason    string `json:"reason"`
	}
	// A pointer, so "field absent" and "field false" stay distinguishable. A
	// plain bool decodes an empty body to false, which reads as a refusal.
	if len(out) == 0 || json.Unmarshal(out, &r) != nil || r.Restarted == nil {
		return restartUnknown, "the coordinator gave no readable answer — check `shabadoo sessions`", nil
	}
	if *r.Restarted {
		return restartDone, "", nil
	}
	return restartSkipped, r.Reason, nil
}

// restartAllIdle restarts every session that is not mid-work, one at a time.
//
// **Every skip is named, with its reason.** A sweep that silently covered a
// subset would be this project's own recurring failure in new clothes — the
// last release's `upgrade --all` printed the node it upgraded and said nothing
// about the one it skipped, so "all" meant one of two and nobody could tell.
//
// Three exclusions, and each is a decision rather than a filter:
//
//   - **The session running the command.** Restarting it kills this process
//     partway through the sweep, so the sessions after it are never touched and
//     nothing reports why. It is skipped and named, to be restarted separately.
//   - **Core sessions**, unless --include-core. A node's core session is the
//     only thing permitted to start sessions there; restarting it is safe but
//     it is also the thing you would use to fix a bad sweep.
//   - **Offline nodes**, as whole nodes. Their sessions are not reachable and a
//     per-session skip line for each would bury the one fact that matters.
//
// The dialog pre-filter here is a courtesy, not the guard. It reads the last
// agent report, which is up to five seconds old; the agent re-captures every
// pane at the moment it acts, and that is what actually decides.
func restartAllIdle(c *client, nodeFlag string, force, includeCore, yes bool) {
	nodes, err := fetchSessions(c)
	if err != nil {
		fatalf("%v", err)
	}
	self := os.Getenv("CLAUDE_SESSION_ID")

	var todo, skipped []restartSkip

	for _, n := range nodes {
		if nodeFlag != "" && n.Node != nodeFlag {
			continue
		}
		if !n.Online {
			skipped = append(skipped, restartSkip{node: n.Node, alias: n.Node + " (whole node)",
				why: "node is offline — its sessions cannot be reached"})
			continue
		}
		for _, s := range n.Sessions {
			t := restartSkip{node: n.Node, raw: s.Name, alias: s.Alias}
			switch {
			case s.Name == "":
				t.why = "no window name in the listing"
			case self != "" && s.SessionID == self:
				t.why = "this is the session running the command — restart it on its own"
			case s.Kind == "core" && !includeCore:
				t.why = "core session — pass --include-core to include it"
			case s.InputState == "dialog":
				t.why = "waiting on a prompt"
			default:
				todo = append(todo, t)
				continue
			}
			skipped = append(skipped, t)
		}
	}

	if len(todo) == 0 {
		fmt.Println("nothing to restart.")
		reportSkips(skipped)
		return
	}

	fmt.Printf("will restart %d session%s, one at a time:\n", len(todo), plural(len(todo)))
	for _, t := range todo {
		fmt.Printf("  %s%s\n", t.alias, nodeSuffix(t.node))
	}
	// BEFORE the prompt, not after the run. What is being left out is part of
	// the decision being asked for — printing it afterwards means somebody who
	// declines never learns what was excluded, and somebody who accepts reads
	// it too late to object.
	reportSkips(skipped)
	if !yes {
		fmt.Print("proceed? [y/N] ")
		var answer string
		fmt.Scanln(&answer)
		if !strings.HasPrefix(strings.ToLower(answer), "y") {
			fmt.Println("cancelled")
			return
		}
	}

	var done, held, unknown int
	for _, t := range todo {
		status, reason, err := restartOne(c, t.node, t.raw, force)
		switch {
		case err != nil:
			fmt.Printf("  ! %s: %v\n", t.alias, err)
			unknown++
		case status == restartDone:
			fmt.Printf("  ✓ %s\n", t.alias)
			done++
		case status == restartSkipped:
			fmt.Printf("  · %s skipped: %s\n", t.alias, reason)
			held++
		default:
			fmt.Printf("  ? %s: %s\n", t.alias, reason)
			unknown++
		}
	}
	// Unknowns are counted separately and never folded into either side. A
	// sweep that could not tell must not round toward the reassuring answer.
	fmt.Printf("\nrestarted %d, left alone %d", done, held)
	if unknown > 0 {
		fmt.Printf(", %d could not be confirmed either way", unknown)
	}
	fmt.Println()
}

// restartSkip is one session the sweep did not restart, and why.
//
// The reason travels with the name because a bare count invites the reader to
// assume it was covered. "left alone 3" and "left alone 3: two at a prompt, one
// is you" are different answers, and only the second one can be acted on.
type restartSkip struct{ node, raw, alias, why string }

func reportSkips(skipped []restartSkip) {
	if len(skipped) == 0 {
		return
	}
	fmt.Printf("\nnot considered (%d):\n", len(skipped))
	for _, s := range skipped {
		fmt.Printf("  · %s%s — %s\n", s.alias, nodeSuffix(s.node), s.why)
	}
}

// shortSession drops the `claude-` prefix and the trailing 8-hex from a session
// id. The hash is what makes two sessions on one project distinguishable and is
// exactly what a person reading a list does not need.
func shortSession(id string) string {
	if s, ok := strings.CutPrefix(id, "human:"); ok {
		return s
	}
	s := strings.TrimPrefix(id, "claude-")
	if i := strings.LastIndex(s, "-"); i > 0 && len(s)-i == 9 {
		return s[:i]
	}
	return s
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 1 {
		return s[:n]
	}
	return s[:n-1] + "…"
}

// ---------------------------------------------------------------------------
// publish / upgrade
// ---------------------------------------------------------------------------
//
// Upgrading a node was scp plus a service restart, per host, per platform, by
// hand — the ritual that produces the version skew the build stamps exist to
// make visible. This is that ritual, as two commands.
//
// Deliberately operator-triggered rather than automatic. The coordinator can
// already drive every pane on every node, so the trust to push a binary was
// always there; what is not there is a good answer to "the new build is broken
// on all four hosts at once". A human deciding when, one node at a time, is the
// answer.

func runPublish(args []string) {
	fset := flag.NewFlagSet("publish", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	version := fset.String("version", "", "version to publish as (default: from the filename or `shabadoo version`)")
	tool := fset.String("tool", "", "publish a SET for another tool, described by the version.json in that directory")
	fset.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: shabadoo publish <file-or-dir>...
       shabadoo publish --tool NAME <dist-dir>

Uploads binaries to the coordinator so nodes can be upgraded to them. The
platform is read from each file by running it, not guessed from its name — a
mislabelled upload would be sent to a host that cannot run it.

  make dist && shabadoo publish dist/     # this binary, every platform at once
  shabadoo publish dist/shabadoo-darwin-arm64

--tool publishes ANOTHER tool's release, which is a SET rather than one file:
the directory must hold each component plus the tool's own version --json output as
version.json, and that manifest is what says which files belong to the set.

  minutes version --json > dist/release/version.json
  shabadoo publish --tool minutes dist/release
  shabadoo upgrade --tool minutes --all

Publishing a tool is PARTIAL by design. No host can build every set — a native
helper may need MSVC or a signing identity — so each machine publishes the set
for its own platform and the coordinator merges them. A node with no set is
skipped rather than failed, because "not published for your platform" and
"published and you are behind" are different answers.

flags:
`)
		fset.PrintDefaults()
	}
	paths := argsAndFlags(fset, args)
	if len(paths) == 0 {
		fset.Usage()
		os.Exit(2)
	}

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}

	if *tool != "" {
		if len(paths) != 1 {
			fatalf("--tool takes exactly one directory: a release set is described " +
				"by the version.json inside it, not assembled from a file list")
		}
		publishToolSet(c, *tool, paths[0])
		return
	}

	var files []string
	for _, arg := range paths {
		info, err := os.Stat(arg)
		if err != nil {
			fatalf("%v", err)
		}
		if !info.IsDir() {
			files = append(files, arg)
			continue
		}
		entries, err := os.ReadDir(arg)
		if err != nil {
			fatalf("%v", err)
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), binName) {
				files = append(files, filepath.Join(arg, e.Name()))
			}
		}
	}
	sort.Strings(files)
	if len(files) == 0 {
		fatalf("no shabadoo binaries found in %s", strings.Join(paths, " "))
	}

	var posted []cliRelease
	var skipped []string
	for _, f := range files {
		ver, platform, err := binaryStamp(f)
		if err != nil {
			warnf("%s: %v", filepath.Base(f), err)
			skipped = append(skipped, filepath.Base(f))
			continue
		}
		if *version != "" {
			ver = *version
		}
		rel, err := publishFile(c, f, ver, platform)
		if err != nil {
			warnf("%s: %v", filepath.Base(f), err)
			skipped = append(skipped, filepath.Base(f))
			continue
		}
		fmt.Printf("published %s %s  %s  %.1f MB\n",
			rel.Version, rel.Platform, rel.SHA256[:12], float64(rel.Size)/(1<<20))
		posted = append(posted, rel)
	}

	// READ IT BACK. An upload that returned 200 says the request was accepted,
	// not that a node can fetch the result — and those are separable, twice in
	// one afternoon on this fleet. Both times a peer discovered it by running
	// `shabadoo releases` themselves before believing an announcement, and both
	// times the announcement was mine.
	//
	// Their words, and the reason this check is here rather than in their
	// habits: *"your pipeline can now prove the entitlement is on a binary
	// nobody can download."* A guard that depends on the recipient being
	// suspicious is not a guard.
	//
	// This asks the same question a node will ask, through the same endpoint,
	// after the write — which is the only form of "it is published" that means
	// anything to the machine that has to pull it.
	if len(posted) > 0 {
		verifyFetchable(c, posted)
	}
	if msg := skippedReport(skipped, len(files)); msg != "" {
		fmt.Fprint(os.Stderr, msg)
		os.Exit(1)
	}
}

// skippedReport says how many files were NOT published, or "" when all were.
//
// A skipped file used to be a warning in the middle of the output, followed by
// exit 0 and "confirmed fetchable: all 2", which counted only what had been
// uploaded. On 2026-12-26 both darwin builds were skipped that way (`go` was
// not on PATH, so their version could not be read), the output was piped
// through `tail`, and the Mac sat a release behind with nothing to upgrade to.
// So the last line names the shortfall and the exit status carries it.
func skippedReport(skipped []string, total int) string {
	if len(skipped) == 0 {
		return ""
	}
	return fmt.Sprintf("\n! %d of %d NOT published: %s\n"+
		"  nodes on those platforms have nothing newer to upgrade to\n",
		len(skipped), total, strings.Join(skipped, ", "))
}

// verifyFetchable confirms every release just uploaded is listed by the
// coordinator, and says plainly which are not.
//
// Not fatal: the upload may genuinely have landed and a listing may be stale or
// briefly unavailable, and failing the command would turn a reporting gap into
// a refusal to publish. But it must never report silence as success — the
// failure being caught here is precisely one that looked like success.
func verifyFetchable(c *client, posted []cliRelease) {
	raw, err := c.do("GET", "/api/releases", nil)
	if err != nil {
		fmt.Printf("\n! could not confirm these are fetchable: %v\n"+
			"  run `shabadoo releases` before telling anybody they can upgrade\n", err)
		return
	}
	var out struct {
		Releases []cliRelease `json:"releases"`
	}
	if json.Unmarshal(raw, &out) != nil {
		// Older coordinators answer a bare array; a decode failure here is not
		// evidence the release is missing, and must not be reported as one.
		fmt.Printf("\n! could not read the release list back; confirm with " +
			"`shabadoo releases` before announcing\n")
		return
	}
	live := map[string]bool{}
	for _, r := range out.Releases {
		live[r.Version+"\x00"+r.Platform] = true
	}
	var missing []string
	for _, r := range posted {
		if !live[r.Version+"\x00"+r.Platform] {
			missing = append(missing, r.Version+" "+r.Platform)
		}
	}
	if len(missing) > 0 {
		fmt.Printf("\n! NOT FETCHABLE despite a successful upload: %s\n"+
			"  a node asking for these would be told there is nothing newer.\n",
			strings.Join(missing, ", "))
		return
	}
	fmt.Printf("\nconfirmed fetchable: all %d listed by the coordinator\n", len(posted))
}

type cliRelease struct {
	Version  string `json:"version"`
	Platform string `json:"platform"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
}

// binaryStamp asks a binary what it is.
//
// Two ways, in order of trust:
//
//  1. Run it (`version --json`). Definitive — it is the binary answering.
//  2. Read its Go build info (`go version -m`), which records both the
//     `-ldflags` stamp and GOOS/GOARCH. Needed for a cross-compiled sibling,
//     which cannot be executed on the machine that built it.
//
// It deliberately does NOT fall back to the filename plus this CLI's own
// version, which is what it did first and what got a darwin build published
// under the version of whatever was in ~/bin — a binary labelled as something
// it is not, then shipped to a host on that label. Guessing the version of a
// file you are about to make every node run is not a thing to do quietly.
func binaryStamp(path string) (version, platform string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	out, runErr := exec.CommandContext(ctx, path, "version", "--json").Output()
	if runErr == nil {
		var got struct {
			Version  string `json:"version"`
			Platform string `json:"platform"`
		}
		if json.Unmarshal(out, &got) == nil && got.Version != "" && got.Platform != "" {
			return got.Version, got.Platform, nil
		}
	}
	return buildInfoStamp(ctx, path)
}

// buildInfoStamp reads a Go binary's embedded build settings.
//
// `go version -m` prints, among others:
//
//	build   -ldflags="-X main.version=8205036 -X main.buildTime=..."
//	build   GOOS=darwin
//	build   GOARCH=arm64
//
// which is exactly the three facts publishing needs, from the file itself.
func buildInfoStamp(ctx context.Context, path string) (version, platform string, err error) {
	out, err := exec.CommandContext(ctx, "go", "version", "-m", path).Output()
	if err != nil {
		return "", "", fmt.Errorf("cannot determine version/platform: it does not run "+
			"here and `go version -m` failed (%v) — pass --version, or publish from "+
			"a machine with Go", err)
	}
	var goos, goarch string
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "build" {
			continue
		}
		switch {
		case strings.HasPrefix(f[1], "GOOS="):
			goos = strings.TrimPrefix(f[1], "GOOS=")
		case strings.HasPrefix(f[1], "GOARCH="):
			goarch = strings.TrimPrefix(f[1], "GOARCH=")
		case strings.HasPrefix(f[1], "-ldflags="):
			version = ldflagValue(strings.Join(f[1:], " "), "main.version")
		}
	}
	if version == "" || goos == "" || goarch == "" {
		return "", "", fmt.Errorf("build info is incomplete (version=%q %s/%s) — "+
			"an unstamped build; use `make dist`, or pass --version", version, goos, goarch)
	}
	return version, goos + "/" + goarch, nil
}

// ldflagValue pulls `-X name=value` out of a recorded -ldflags string.
func ldflagValue(ldflags, name string) string {
	_, rest, found := strings.Cut(ldflags, "-X "+name+"=")
	if !found {
		return ""
	}
	// Ends at the next space or the closing quote of the whole -ldflags value.
	return strings.TrimRight(strings.Fields(rest)[0], `"`)
}

func publishFile(c *client, path, version, platform string) (cliRelease, error) {
	f, err := os.Open(path)
	if err != nil {
		return cliRelease{}, err
	}
	defer f.Close()

	q := url.Values{"version": {version}, "platform": {platform}}
	raw, err := c.doStream("POST", "/api/releases?"+q.Encode(), f)
	if err != nil {
		return cliRelease{}, err
	}
	var rel cliRelease
	if err := json.Unmarshal(raw, &rel); err != nil {
		return cliRelease{}, fmt.Errorf("decode: %w", err)
	}
	return rel, nil
}

func runUpgrade(args []string) {
	fset := flag.NewFlagSet("upgrade", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	version := fset.String("version", "", "version to install (default: the newest published for that platform)")
	all := fset.Bool("all", false, "upgrade every connected node, one at a time")
	tool := fset.String("tool", "", "install another tool's release set instead of shabadoo itself")
	fset.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: shabadoo upgrade <node>... | --all

Tells a node to replace its own binary with one published to the coordinator
and restart. The node verifies the checksum AND runs the staged binary before
swapping, so a wrong-architecture or truncated download is refused rather than
installed.

  shabadoo publish dist/ && shabadoo upgrade --all
  shabadoo upgrade mac --version a8a7cfc

flags:
`)
		fset.PrintDefaults()
	}
	targets := argsAndFlags(fset, args)

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}

	if *all {
		nodes, err := fetchSessions(c)
		if err != nil {
			fatalf("%v", err)
		}
		targets = nil
		for _, n := range nodes {
			if n.Online {
				targets = append(targets, n.Node)
			}
		}
	}
	if len(targets) == 0 {
		fset.Usage()
		os.Exit(2)
	}

	// Upgrade the COORDINATOR first, then the nodes.
	//
	// The hub decodes an agent's report with DisallowUnknownFields, so a node
	// newer than the coordinator can send a field the coordinator rejects — and
	// a rejected report is not a degraded report, it is no report: that node's
	// entire session list disappears while the agent still shows as connected.
	// Learned by doing it, with the whole fleet reading as zero sessions.
	//
	// A warning rather than a refusal: the version strings are `git describe`
	// output and cannot be ordered (see The downgrade guard), so this can spot
	// "they differ" and must not pretend to know which is newer.
	if *tool != "" {
		installToolOnNodes(c, *tool, *version, targets)
		return
	}

	if hv := hubVersion(c); hv != "" && *version != "" && hv != *version {
		fmt.Fprintf(os.Stderr,
			"warning: coordinator is %s and you are upgrading nodes to %s.\n"+
				"         Upgrade the coordinator FIRST if %s is newer — it rejects\n"+
				"         reports carrying fields it does not know, and a rejected\n"+
				"         report empties that node's session list entirely.\n\n",
			hv, *version, *version)
	}

	failed := 0
	for _, target := range targets {
		// One at a time, and each is confirmed back online before the next is
		// touched. Upgrading in parallel would turn one bad build into every
		// node offline simultaneously, which is the failure this whole design
		// is arranged to avoid.
		if err := upgradeOne(c, target, *version); err != nil {
			failed++
			fmt.Printf("%-8s FAILED  %v\n", target, err)
			continue
		}
	}
	if failed > 0 {
		os.Exit(1)
	}
}

func upgradeOne(c *client, node, version string) error {
	before := nodeVersion(c, node)

	raw, err := c.do("POST", "/api/upgrade", map[string]any{"node": node, "version": version})
	if err != nil {
		return err
	}
	var out struct {
		Version  string `json:"version"`
		Platform string `json:"platform"`
	}
	json.Unmarshal(raw, &out)

	if before == out.Version {
		fmt.Printf("%-8s %s  already current\n", node, out.Version)
		return nil
	}
	fmt.Printf("%-8s %s -> %s (%s), waiting for reconnect", node, before, out.Version, out.Platform)

	// The agent exits and its service manager restarts it three seconds later.
	// Waiting here rather than returning immediately is the point: an upgrade
	// nobody confirmed is a node you believe is fine.
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)
		fmt.Print(".")
		if v := nodeVersion(c, node); v == out.Version {
			fmt.Printf(" online at %s\n", v)
			return nil
		}
	}
	fmt.Println()
	return fmt.Errorf("did not come back at %s within 60s — the previous binary is at "+
		"<path>.prev on that host", out.Version)
}

// nodeVersion reports what a node last logged in as, or "" if it is offline.
func nodeVersion(c *client, node string) string {
	nodes, err := fetchSessions(c)
	if err != nil {
		return ""
	}
	for _, n := range nodes {
		if n.Node == node && n.Online {
			return n.Version
		}
	}
	return ""
}

func runReleases(args []string) {
	fset := flag.NewFlagSet("releases", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	fset.Parse(args)

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	raw, err := c.do("GET", "/api/releases", nil)
	if err != nil {
		fatalf("%v", err)
	}
	var out struct {
		Releases []struct {
			cliRelease
			Published int64 `json:"published"`
		} `json:"releases"`
		Nodes map[string]struct {
			Platform string `json:"platform"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		fatalf("decode: %v", err)
	}
	for _, r := range out.Releases {
		fmt.Printf("%-12s %-14s %s  %.1f MB  %s\n", r.Version, r.Platform,
			r.SHA256[:12], float64(r.Size)/(1<<20),
			time.Unix(r.Published, 0).Format("01-02 15:04"))
	}
	if len(out.Releases) == 0 {
		fmt.Println("(nothing published — `shabadoo publish dist/`)")
	}
	if len(out.Nodes) > 0 {
		fmt.Println()
		for node, n := range out.Nodes {
			fmt.Printf("%-8s %s\n", node, n.Platform)
		}
	}
}

// ---------------------------------------------------------------------------
// revocation
// ---------------------------------------------------------------------------

func runDisconnect(args []string) {
	fset := flag.NewFlagSet("disconnect", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	fset.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: shabadoo disconnect <node>...

Drops a node's live session: its stream closes and its token stops working
immediately.

This is the half of revocation that authorized_agents cannot do. Removing a key
from that file stops the NEXT login, so an agent already holding a token keeps
driving every pane on its host until it happens to reconnect — possibly days.

To cut a host off permanently, do both:

  1. remove its key from the coordinator's authorized_agents
  2. shabadoo disconnect <node>

On its own this is temporary: the agent dials back in within seconds, and is
refused only if its key is gone.

flags:
`)
		fset.PrintDefaults()
	}
	nodes := argsAndFlags(fset, args)
	if len(nodes) == 0 {
		fset.Usage()
		os.Exit(2)
	}

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	for _, node := range nodes {
		raw, err := c.do("POST", "/api/nodes/disconnect", map[string]any{"node": node})
		if err != nil {
			warnf("%s: %v", node, err)
			continue
		}
		var out struct {
			Disconnected bool `json:"disconnected"`
		}
		json.Unmarshal(raw, &out)
		if out.Disconnected {
			fmt.Printf("%-8s disconnected — it will dial back in unless its key is "+
				"removed from authorized_agents\n", node)
		} else {
			fmt.Printf("%-8s was not connected\n", node)
		}
	}
}

func runRevoke(args []string) {
	fset := flag.NewFlagSet("revoke", flag.ExitOnError)
	coord := fset.String("coord", "", "coordinator base URL")
	fset.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: shabadoo revoke <device>...

Revokes an enrolled human credential — a browser, a phone, a CLI. The device is
named by its label or its id prefix, as shown by `+"`shabadoo devices`"+`.

Effective immediately and permanently: the token is deleted, so the client is
signed out on its next request and cannot renew. Re-pairing is the only way
back. To cut off a NODE instead, see `+"`shabadoo disconnect`"+`.

flags:
`)
		fset.PrintDefaults()
	}
	wanted := argsAndFlags(fset, args)
	if len(wanted) == 0 {
		fset.Usage()
		os.Exit(2)
	}

	c, err := newClient(*coord)
	if err != nil {
		fatalf("%v", err)
	}
	raw, err := c.do("GET", "/api/devices", nil)
	if err != nil {
		fatalf("%v", err)
	}
	var list struct {
		Devices []struct {
			ID    string `json:"ID"`
			Label string `json:"Label"`
			Scope string `json:"Scope"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		fatalf("decode: %v", err)
	}

	for _, want := range wanted {
		// Same resolution rule as panes and folders: exact first, then prefix
		// or substring, and an ambiguous match is an error. Revoking the wrong
		// credential signs someone out of a device they are holding.
		var matches []struct{ id, label string }
		for _, d := range list.Devices {
			switch {
			case d.Label == want || d.ID == want:
				matches = append(matches[:0], struct{ id, label string }{d.ID, d.Label})
				goto resolved
			case strings.HasPrefix(d.ID, want) || strings.Contains(strings.ToLower(d.Label), strings.ToLower(want)):
				matches = append(matches, struct{ id, label string }{d.ID, d.Label})
			}
		}
	resolved:
		if len(matches) == 0 {
			warnf("no device matching %q — try `shabadoo devices`", want)
			continue
		}
		if len(matches) > 1 {
			var lines []string
			for _, m := range matches {
				lines = append(lines, fmt.Sprintf("%s (%s)", m.label, shortID(m.id)))
			}
			sort.Strings(lines)
			warnf("%q is ambiguous:\n  %s", want, strings.Join(lines, "\n  "))
			continue
		}

		m := matches[0]
		fmt.Printf("revoke %s (%s)? this signs it out permanently [y/N] ", m.label, shortID(m.id))
		var answer string
		fmt.Scanln(&answer)
		if !strings.HasPrefix(strings.ToLower(answer), "y") {
			fmt.Println("cancelled")
			continue
		}
		if _, err := c.do("POST", "/api/devices/revoke", map[string]any{"device_id": m.id}); err != nil {
			warnf("%s: %v", m.label, err)
			continue
		}
		fmt.Printf("revoked %s\n", m.label)
	}
}

// waitForSession blocks until the coordinator can see the session that was just
// started, or says plainly that it cannot.
//
// `open` used to return as soon as the AGENT had made the window, which is
// several seconds before the coordinator knows about it — agents report every
// five seconds. So the obvious next step, addressing the new session by name,
// failed with "no session matches", and the obvious workaround was a sleep.
//
// Three sessions independently wrote the same poll loop, which is not three
// people being careless: it is a missing primitive. A caller that has to invent
// the same wait each time is being handed a race, and each hand-rolled version
// picked a different timeout and none of them distinguished "not yet" from
// "never".
//
// Bounded, and a timeout is reported as UNKNOWN rather than as failure. The
// window really was created — the POST succeeded — so claiming the open failed
// would be worse than saying the coordinator has not caught up.
func waitForSession(c *client, node, path string) {
	const (
		limit = 25 * time.Second
		tick  = time.Second
	)
	want := resolve(path)
	deadline := time.Now().Add(limit)
	for {
		nodes, err := fetchSessions(c)
		if err == nil {
			for _, n := range nodes {
				if n.Node != node {
					continue
				}
				for _, sess := range n.Sessions {
					if resolve(sess.CWD) == want {
						fmt.Printf("  registered as %s — addressable by name now\n", sess.Alias)
						return
					}
				}
			}
		}
		if time.Now().After(deadline) {
			// Never silence. A caller that reads this as success and
			// immediately sends by name gets the failure this exists to remove,
			// and would have no idea why.
			fmt.Printf("  the window was created, but the coordinator has not reported it "+
				"within %s — addressing it by name may fail until it does\n", limit)
			return
		}
		time.Sleep(tick)
	}
}

// payloadAdvice says what to do about a node whose ~/.claude differs from the
// payload in its binary, and the direction decides the answer.
//
// A file that is OLDER on disk than the build is stale guidance, and `setup`
// fixes it. A file that is NEWER is an edit made after the build, and `setup`
// would revert it: the fix is to vendor it into the next build. This used to
// say "run setup" for both, which for the second case is the one command that
// destroys the edit.
func payloadAdvice(pending, localNewer int) string {
	older := pending - localNewer
	switch {
	case localNewer <= 0:
		return fmt.Sprintf(", %d config file%s pending — run `shabadoo setup` there",
			pending, plural(pending))
	case older <= 0:
		return fmt.Sprintf(", %d config file%s edited after this build — vendor %s into the next build (`make vendor`); `setup` would revert %s",
			localNewer, plural(localNewer), them(localNewer), them(localNewer))
	}
	return fmt.Sprintf(", %d config file%s differ: %d older (run `shabadoo setup` there), %d edited after this build (`make vendor` first, or setup reverts %s)",
		pending, plural(pending), older, localNewer, them(localNewer))
}

func them(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// mintedScopeMatches reports whether the scope a coordinator minted is the one
// that was asked for. "full" and "" are the same scope.
func mintedScopeMatches(asked, got string) bool {
	norm := func(s string) string {
		if s == "full" {
			return ""
		}
		return s
	}
	return norm(asked) == norm(got)
}
