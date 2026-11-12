package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	acme "github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/WolfcastleDE/domain-reseller-api-cert-manager-webhook/internal/api"
)

// fakeAPI mimics the DNS endpoints of the Domain Reseller API, including its
// habit of answering business errors with HTTP 200 + success=false.
type fakeAPI struct {
	mu      sync.Mutex
	zones   map[string][]api.Record
	nextID  int
	apiKey  string
	creates int
	deletes int
}

func newFakeAPI(zones ...string) *fakeAPI {
	f := &fakeAPI{zones: map[string][]api.Record{}, apiKey: "drapi_test", nextID: 100}
	for _, z := range zones {
		f.zones[z] = []api.Record{{ID: "1", Type: "A", Name: "@", Content: "192.0.2.1", TTL: 3600}}
	}
	return f
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(v map[string]any) { _ = json.NewEncoder(w).Encode(v) }

	if r.Header.Get("Authorization") != "Bearer "+f.apiKey {
		w.WriteHeader(http.StatusUnauthorized)
		reply(map[string]any{"success": false, "error": "Invalid API key"})
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/dns/"), "/")
	zone := parts[0]
	recs, ok := f.zones[zone]
	if !ok {
		reply(map[string]any{"success": false, "error": "Domain not found"})
		return
	}
	switch {
	case r.Method == http.MethodGet && len(parts) == 1:
		reply(map[string]any{"success": true, "data": map[string]any{"domain": zone, "useManagedDns": true, "records": recs}})
	case r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "records":
		var in api.Record
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.nextID++
		in.ID = strconv.Itoa(f.nextID)
		f.zones[zone] = append(recs, in)
		f.creates++
		reply(map[string]any{"success": true, "data": in})
	case r.Method == http.MethodDelete && len(parts) == 3:
		for i, rec := range recs {
			if rec.ID == parts[2] {
				f.zones[zone] = append(recs[:i:i], recs[i+1:]...)
				f.deletes++
				reply(map[string]any{"success": true, "message": "DNS record deleted"})
				return
			}
		}
		reply(map[string]any{"success": false, "error": "record not found"})
	default:
		w.WriteHeader(http.StatusNotFound)
		reply(map[string]any{"success": false, "error": "NOT_FOUND"})
	}
}

func (f *fakeAPI) txt(zone, name string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.zones[zone] {
		if r.Type == "TXT" && r.Name == name {
			out = append(out, r.Content)
		}
	}
	return out
}

func testSolver(t *testing.T, f *fakeAPI) (*solver, string) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	s := newSolver()
	s.getSecret = func(_ context.Context, ns, name, key string) (string, error) {
		if ns == "cert-manager" && name == "drapi" && key == "api-key" {
			return "drapi_test\n", nil // trailing newline as from "echo … | kubectl create secret"
		}
		return "", errors.New("secret not found")
	}
	if err := s.Initialize(nil, nil); err != nil {
		t.Fatal(err)
	}
	return s, srv.URL
}

func challenge(apiURL, fqdn, zone, key string, extra map[string]any) *acme.ChallengeRequest {
	cfg := map[string]any{"apiKeySecretRef": map[string]any{"name": "drapi"}, "apiUrl": apiURL}
	for k, v := range extra {
		cfg[k] = v
	}
	raw, _ := json.Marshal(cfg)
	return &acme.ChallengeRequest{
		ResourceNamespace: "cert-manager",
		ResolvedFQDN:      fqdn,
		ResolvedZone:      zone,
		Key:               key,
		Config:            &extapi.JSON{Raw: raw},
	}
}

func TestPresentAndCleanUp(t *testing.T) {
	f := newFakeAPI("example.com")
	s, url := testSolver(t, f)

	apex := challenge(url, "_acme-challenge.example.com.", "example.com.", "k-apex", nil)
	wild := challenge(url, "_acme-challenge.example.com.", "example.com.", "k-wildcard", nil)
	sub := challenge(url, "_acme-challenge.Shop.Example.com.", "example.com.", "k-sub", nil)

	for _, ch := range []*acme.ChallengeRequest{apex, wild, sub, apex} { // apex twice: idempotent
		if err := s.Present(ch); err != nil {
			t.Fatal(err)
		}
	}
	if f.creates != 3 {
		t.Fatalf("creates = %d, want 3", f.creates)
	}
	if got := f.txt("example.com", "_acme-challenge"); len(got) != 2 {
		t.Fatalf("apex TXT = %v", got)
	}
	if got := f.txt("example.com", "_acme-challenge.shop"); len(got) != 1 || got[0] != "k-sub" {
		t.Fatalf("sub TXT = %v", got)
	}

	if err := s.CleanUp(apex); err != nil {
		t.Fatal(err)
	}
	if got := f.txt("example.com", "_acme-challenge"); len(got) != 1 || got[0] != "k-wildcard" {
		t.Fatalf("after cleanup TXT = %v (must keep the parallel wildcard challenge)", got)
	}
	if err := s.CleanUp(apex); err != nil { // already gone
		t.Fatal(err)
	}
	if err := s.CleanUp(wild); err != nil {
		t.Fatal(err)
	}
	if err := s.CleanUp(sub); err != nil {
		t.Fatal(err)
	}
	if f.deletes != 3 {
		t.Fatalf("deletes = %d, want 3", f.deletes)
	}
	// The unrelated A record survives.
	if n := len(f.zones["example.com"]); n != 1 {
		t.Fatalf("zone has %d records left, want 1", n)
	}
}

func TestZoneOverride(t *testing.T) {
	// cert-manager resolved a delegated subzone, but the records live in the
	// parent zone of the account.
	f := newFakeAPI("example.com")
	s, url := testSolver(t, f)
	ch := challenge(url, "_acme-challenge.dev.example.com.", "dev.example.com.", "k", map[string]any{"zone": "example.com"})
	if err := s.Present(ch); err != nil {
		t.Fatal(err)
	}
	if got := f.txt("example.com", "_acme-challenge.dev"); len(got) != 1 {
		t.Fatalf("TXT = %v", got)
	}
}

func TestErrors(t *testing.T) {
	f := newFakeAPI("example.com")
	s, url := testSolver(t, f)

	err := s.Present(challenge(url, "_acme-challenge.other.org.", "other.org.", "k", nil))
	if err == nil || !errors.Is(err, api.ErrNotFound) || !strings.Contains(err.Error(), "managed DNS") {
		t.Fatalf("unknown zone: %v", err)
	}
	// CleanUp on a zone that no longer exists must not block cert-manager.
	if err := s.CleanUp(challenge(url, "_acme-challenge.other.org.", "other.org.", "k", nil)); err != nil {
		t.Fatalf("cleanup on unknown zone: %v", err)
	}

	ch := challenge(url, "_acme-challenge.example.com.", "example.com.", "k", nil)
	ch.ResourceNamespace = "team-a"
	if err := s.Present(ch); err == nil || !strings.Contains(err.Error(), "secret") {
		t.Fatalf("missing secret: %v", err)
	}

	f.apiKey = "drapi_rotated"
	if err := s.Present(challenge(url, "_acme-challenge.example.com.", "example.com.", "k", nil)); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("bad key: %v", err)
	}

	if err := s.Present(challenge(url, "_acme-challenge.example.net.", "example.com.", "k", nil)); err == nil {
		t.Fatal("fqdn outside zone must fail")
	}
}

func TestLoadConfig(t *testing.T) {
	if _, err := loadConfig(nil); err == nil {
		t.Fatal("nil config must fail")
	}
	if _, err := loadConfig(&extapi.JSON{Raw: []byte(`{"apiKeySecretRef":{}}`)}); err == nil {
		t.Fatal("missing secret name must fail")
	}
	if _, err := loadConfig(&extapi.JSON{Raw: []byte(`{"apiKeySecretRef":{"name":"a"},"ttl":30}`)}); err == nil {
		t.Fatal("ttl < 60 must fail")
	}
	cfg, err := loadConfig(&extapi.JSON{Raw: []byte(`{"apiKeySecretRef":{"name":"a"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.APIKeySecretRef.Key != "api-key" || cfg.TTL != 60 {
		t.Fatalf("defaults: %+v", cfg)
	}
}

func TestSameName(t *testing.T) {
	for _, tc := range []struct {
		api, want string
		ok        bool
	}{
		{"_acme-challenge", "_acme-challenge", true},
		{"_ACME-Challenge.", "_acme-challenge", true},
		{"_acme-challenge.example.com", "_acme-challenge", true},
		{"", "@", true},
		{"example.com.", "@", true},
		{"_acme-challenge.www", "_acme-challenge", false},
	} {
		if got := sameName(tc.api, tc.want, "example.com"); got != tc.ok {
			t.Errorf("sameName(%q,%q) = %v", tc.api, tc.want, got)
		}
	}
	if unquote(`"abc"`) != "abc" || unquote("abc") != "abc" {
		t.Error("unquote")
	}
}
