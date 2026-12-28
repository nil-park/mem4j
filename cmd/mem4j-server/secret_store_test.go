package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nil-park/mem4j/internal/siwc"
)

type fakeSecretManager struct {
	mu            sync.Mutex
	versions      []string // payloads; version N is at index N-1
	destroyed     []string
	failAdds      int
	destroyStatus string // error status for destroy requests
	accesses      int
}

func (f *fakeSecretManager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name := func(n int) string { return fmt.Sprintf("projects/p/secrets/s/versions/%d", n) }
	switch {
	case strings.HasSuffix(r.URL.Path, "/versions/latest:access"):
		f.accesses++
		if len(f.versions) == 0 {
			http.Error(w, `{"error":{"status":"NOT_FOUND"}}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name":    name(len(f.versions)),
			"payload": secretPayload{Data: []byte(f.versions[len(f.versions)-1])},
		})
	case strings.HasSuffix(r.URL.Path, ":addVersion"):
		if f.failAdds > 0 {
			f.failAdds--
			http.Error(w, `{"error":{"status":"UNAVAILABLE"}}`, http.StatusServiceUnavailable)
			return
		}
		var in struct {
			Payload secretPayload `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		f.versions = append(f.versions, string(in.Payload.Data))
		_ = json.NewEncoder(w).Encode(map[string]string{"name": name(len(f.versions))})
	case strings.HasSuffix(r.URL.Path, ":destroy"):
		if f.destroyStatus != "" {
			http.Error(w, `{"error":{"status":"`+f.destroyStatus+`"}}`, http.StatusBadRequest)
			return
		}
		f.destroyed = append(f.destroyed, strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), ":destroy"))
		_, _ = io.WriteString(w, "{}")
	default:
		http.NotFound(w, r)
	}
}

func newTestSecretStore(t *testing.T, f *fakeSecretManager) *secretStore {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	s := newSecretStore(srv.Client(), "p", newLogger(io.Discard))
	s.secretURL = srv.URL + "/projects/p/secrets/s"
	s.versionURL = srv.URL + "/"
	s.retryDelay = time.Millisecond
	return s
}

func signIn(refreshToken string) siwc.Credentials {
	return siwc.Credentials{ClientID: "c", AccessToken: "a", RefreshToken: refreshToken, Scopes: []string{siwc.PlanUsageScope}}
}

func encodeSignIn(t *testing.T, creds siwc.Credentials) string {
	t.Helper()
	raw, err := json.Marshal(creds)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSecretStorePicksUpSignInUploadedWhileSignedOut(t *testing.T) {
	f := &fakeSecretManager{}
	s := newTestSecretStore(t, f)
	if creds, exists, err := s.Load(t.Context()); err != nil || exists || creds.HasTokens() {
		t.Fatalf("empty secret: creds = %+v, exists = %v, err = %v", creds, exists, err)
	}
	f.versions = []string{encodeSignIn(t, signIn("r1"))}
	for range 2 {
		creds, exists, err := s.Load(t.Context())
		if err != nil || !exists || creds.RefreshToken != "r1" {
			t.Fatalf("uploaded secret: creds = %+v, exists = %v, err = %v", creds, exists, err)
		}
		creds.Scopes[0] = "changed by the caller"
	}
	if f.accesses != 2 {
		t.Errorf("accesses = %d, want 2 because a signed-in state stays in memory", f.accesses)
	}
	if creds, _, _ := s.Load(t.Context()); !creds.HasScope(siwc.PlanUsageScope) {
		t.Error("caller changed the stored scopes")
	}
}

func TestSecretStoreSaveReplacesOnlyTheKnownVersion(t *testing.T) {
	f := &fakeSecretManager{versions: []string{"{}", encodeSignIn(t, signIn("r1"))}}
	s := newTestSecretStore(t, f)
	if _, _, err := s.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Save(canceled, signIn("r2")); err != nil {
		t.Fatal(err)
	}
	if len(f.versions) != 3 || !strings.Contains(f.versions[2], `"r2"`) {
		t.Fatalf("versions = %q; want the new token saved despite cancellation", f.versions)
	}
	if want := []string{"projects/p/secrets/s/versions/2"}; !slices.Equal(f.destroyed, want) {
		t.Errorf("destroyed = %q, want %q", f.destroyed, want)
	}
}

func TestSecretStoreSavesAgainAfterFailure(t *testing.T) {
	f := &fakeSecretManager{versions: []string{encodeSignIn(t, signIn("r1"))}, failAdds: saveAttempts}
	s := newTestSecretStore(t, f)
	if _, _, err := s.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(t.Context(), signIn("r2")); err != nil {
		t.Fatal(err)
	}
	if len(f.versions) != 1 || len(f.destroyed) != 0 {
		t.Fatalf("versions = %q, destroyed = %q; the old version must stay until the new one is saved", f.versions, f.destroyed)
	}
	if _, _, err := s.Load(t.Context()); err != nil || len(f.versions) != 1 {
		t.Fatalf("versions = %q, err = %v; want no new attempt right after a failure", f.versions, err)
	}
	s.nextSave = time.Time{}
	creds, exists, err := s.Load(t.Context())
	if err != nil || !exists || creds.RefreshToken != "r2" {
		t.Fatalf("creds = %+v, exists = %v, err = %v; want the token kept in memory", creds, exists, err)
	}
	if len(f.versions) != 2 || !strings.Contains(f.versions[1], `"r2"`) {
		t.Errorf("versions = %q; want the token saved by a later Load", f.versions)
	}
}

func TestSecretStoreSignedOutStateKeepsUploadedSignIn(t *testing.T) {
	f := &fakeSecretManager{versions: []string{encodeSignIn(t, signIn("r1"))}}
	s := newTestSecretStore(t, f)
	if _, _, err := s.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(t.Context(), siwc.Credentials{ClientID: "c"}); err != nil {
		t.Fatal(err)
	}
	if creds, exists, err := s.Load(t.Context()); err != nil || exists || creds.HasTokens() {
		t.Fatalf("creds = %+v, exists = %v, err = %v; want the rejected version ignored", creds, exists, err)
	}
	f.versions = append(f.versions, encodeSignIn(t, signIn("uploaded")))
	creds, exists, err := s.Load(t.Context())
	if err != nil || !exists || creds.RefreshToken != "uploaded" || len(f.versions) != 2 {
		t.Errorf("creds = %+v, exists = %v, err = %v, versions = %q; want the uploaded sign-in", creds, exists, err, f.versions)
	}
}

func TestSecretStoreForgetsVersionsAlreadyDestroyed(t *testing.T) {
	f := &fakeSecretManager{versions: []string{encodeSignIn(t, signIn("r1"))}, destroyStatus: "FAILED_PRECONDITION"}
	s := newTestSecretStore(t, f)
	if _, _, err := s.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = s.Save(t.Context(), signIn("r2"))
	if len(s.stale) != 0 {
		t.Errorf("stale = %q, want none", s.stale)
	}
}

func TestSecretStoreRetriesDestroyingReplacedVersions(t *testing.T) {
	f := &fakeSecretManager{versions: []string{encodeSignIn(t, signIn("r1"))}, destroyStatus: "UNAVAILABLE"}
	s := newTestSecretStore(t, f)
	if _, _, err := s.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = s.Save(t.Context(), signIn("r2"))
	f.destroyStatus = ""
	_ = s.Save(t.Context(), signIn("r3"))
	want := []string{"projects/p/secrets/s/versions/1", "projects/p/secrets/s/versions/2"}
	if !slices.Equal(f.destroyed, want) {
		t.Errorf("destroyed = %q, want %q", f.destroyed, want)
	}
}

func TestSecretStoreLockStopsWaitingWhenCanceled(t *testing.T) {
	s := newTestSecretStore(t, &fakeSecretManager{})
	unlock, err := s.Lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Lock(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	unlock()
	if unlock, err = s.Lock(t.Context()); err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	unlock()
}

func TestSIWCQueryReportsSignedOut(t *testing.T) {
	var embedded []string
	srv := newTestServer(&fakeGraph{}, &embedded)
	srv.siwc = siwc.NewClientWithStore(newTestSecretStore(t, &fakeSecretManager{}))
	if rec := post(srv, "/v1/siwc-query", "Bearer test-key", `{"prompt":"p"}`); rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", rec.Code)
	}
}
