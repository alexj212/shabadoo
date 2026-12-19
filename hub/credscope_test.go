package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A device whose scope this build does not know (minted by a newer build, or
// left in hub.db by one before a downgrade) must be admitted to NOTHING. Until
// 2026-12-19 any scope but "read" was full access. Pinned end to end through
// the real device store and middleware, with the known scopes as the control:
// a middleware that refused everything would pass the first half alone.
func TestUnknownScopeIsAdmittedToNothing(t *testing.T) {
	d := NewDeviceStore()
	tokenFor := func(scope string) string {
		code := d.NewScopedEnrolCode(Identity{Tenant: "alex", Email: "a@example.com"}, scope)
		tok, _, err := d.Redeem(code, "dev-"+scope)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	ran := false
	h := Middleware(d, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ran = true }))
	call := func(method, token string) (int, string) {
		ran = false
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, deviceReqMethod(method, token))
		return rec.Code, rec.Body.String()
	}

	unknown := tokenFor("admin-2027")
	for _, m := range []string{"GET", "POST", "PUT"} {
		code, body := call(m, unknown)
		if code != http.StatusForbidden || ran {
			t.Errorf("%s with an unknown scope: status %d, handler ran %v; want 403 and no handler", m, code, ran)
		}
		if !strings.Contains(body, "do not discard") {
			t.Errorf("the refusal must tell the client its token is still good: %q", body)
		}
	}

	for _, scope := range []string{ScopeFull, ScopeRead} {
		if code, _ := call("GET", tokenFor(scope)); code != http.StatusOK || !ran {
			t.Errorf("GET with scope %q: status %d, handler ran %v; want it admitted", scope, code, ran)
		}
	}
}

// writeAllowed is the second gate, and must fail closed on its own too.
func TestWriteCheckRefusesAnUnknownScope(t *testing.T) {
	for _, tc := range []struct {
		scope, method string
		want          bool
	}{
		{"admin-2027", "GET", false},
		{"admin-2027", "POST", false},
		{"Read", "GET", false}, // case matters: not a known scope
		{ScopeFull, "POST", true},
		{"full", "POST", true},
		{ScopeRead, "GET", true},
		{ScopeRead, "POST", false},
	} {
		r := httptest.NewRequest(tc.method, "/api/send", nil)
		r = r.WithContext(context.WithValue(r.Context(), identityKey{}, Identity{Tenant: "alex", Scope: tc.scope}))
		if got := writeAllowed(r); got != tc.want {
			t.Errorf("scope %q %s: writeAllowed = %v, want %v", tc.scope, tc.method, got, tc.want)
		}
	}
}

// Minting refuses a scope it does not know instead of widening it to full,
// which is what it used to do.
func TestMintingRefusesAnUnknownScope(t *testing.T) {
	st := testStore(t)
	d := NewDeviceStore()
	h := &humanAPI{hub: New(nil, st.s), store: st.s, devices: d, now: time.Now}
	mint := func(caller Identity, body string) (int, string) {
		r := httptest.NewRequest("POST", "/api/devices/code", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), identityKey{}, caller))
		rec := httptest.NewRecorder()
		h.enrolCode(rec, r)
		var got struct {
			Scope string `json:"scope"`
		}
		json.Unmarshal(rec.Body.Bytes(), &got)
		return rec.Code, got.Scope
	}
	full := Identity{Tenant: "alex"}

	if code, _ := mint(full, `{"scope":"admin-2027"}`); code != http.StatusBadRequest {
		t.Errorf("unknown scope: status %d, want 400", code)
	}
	if code, scope := mint(full, `{"scope":"read"}`); code != http.StatusOK || scope != ScopeRead {
		t.Errorf("read: status %d scope %q", code, scope)
	}
	if code, scope := mint(full, `{"scope":"full"}`); code != http.StatusOK || scope != ScopeFull {
		t.Errorf(`"full": status %d scope %q, want the empty scope`, code, scope)
	}
	if code, scope := mint(full, `{}`); code != http.StatusOK || scope != ScopeFull {
		t.Errorf("no scope: status %d scope %q", code, scope)
	}
	if code, scope := mint(Identity{Tenant: "alex", Scope: ScopeRead}, `{}`); code != http.StatusOK || scope != ScopeRead {
		t.Errorf("a read-only caller must only mint read: status %d scope %q", code, scope)
	}
}

// A renewal that could not be saved leaves a working token, so it must not be
// a 401, which tells a client to discard the token and re-pair (found by
// shaba-esp32). Pinned as the pair: a refused token is still 401.
func TestRenewalTellsAFailedSaveFromARefusedToken(t *testing.T) {
	st := testStore(t)
	d, err := OpenDeviceStore(context.Background(), st.s)
	if err != nil {
		t.Fatal(err)
	}
	h := &humanAPI{hub: New(nil, st.s), store: st.s, devices: d, now: time.Now}
	code := d.NewEnrolCode(Identity{Tenant: DefaultTenant, Email: "a@example.com"})
	_, dev, err := d.Redeem(code, "phone")
	if err != nil {
		t.Fatal(err)
	}
	renew := func(deviceID string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/devices/renew", nil)
		r = r.WithContext(context.WithValue(r.Context(), identityKey{},
			Identity{Tenant: DefaultTenant, Sub: "device:" + deviceID}))
		rec := httptest.NewRecorder()
		h.renewDevice(rec, r)
		return rec
	}

	if rec := renew(dev.ID); rec.Code != http.StatusOK || rec.Header().Get("X-Shabadoo-Token-Expires") == "" {
		t.Fatalf("a healthy renewal: status %d, expiry header %q", rec.Code, rec.Header().Get("X-Shabadoo-Token-Expires"))
	}
	if rec := renew("no-such-device"); rec.Code != http.StatusUnauthorized {
		t.Errorf("an unknown device: status %d, want 401", rec.Code)
	}

	st.s.db.Close() // the save now fails; the token is untouched
	rec := renew(dev.ID)
	if rec.Code == http.StatusUnauthorized || rec.Code < 500 {
		t.Errorf("a failed save: status %d, want a 5xx, never 401", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("a failed save should say when to retry")
	}
}

func deviceReqMethod(method, token string) *http.Request {
	r := httptest.NewRequest(method, "/api/sessions", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	return r
}
