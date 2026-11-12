package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestErrorsAreSurfaced(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		notFound bool
	}{
		{"success false on 200", 200, `{"success":false,"error":"Domain not found"}`, true},
		{"404 json", 404, `{"success":false,"error":"Standalone DNS zone not found"}`, true},
		{"401", 401, `{"success":false,"error":"Invalid API key"}`, false},
		{"403 with message", 403, `{"success":false,"error":"Forbidden","message":"This API key lacks the required permission scope for this endpoint."}`, false},
		{"429 plain text", 429, `Too Many Requests`, false},
		{"500 empty", 500, ``, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := New(srv.URL, "k", "").ListRecords(context.Background(), "example.com")
			if err == nil {
				t.Fatal("expected error")
			}
			if tc.status == 403 && !strings.Contains(err.Error(), "permission scope") {
				t.Fatalf("403 reason lost: %v", err)
			}
			if got := errors.Is(err, ErrNotFound); got != tc.notFound {
				t.Fatalf("errors.Is(ErrNotFound)=%v, want %v (%v)", got, tc.notFound, err)
			}
		})
	}
}

func TestRequestShape(t *testing.T) {
	var gotAuth, gotUA, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotUA, gotPath = r.Header.Get("Authorization"), r.Header.Get("User-Agent"), r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"success":true,"data":{"id":"42","type":"TXT","name":"_acme-challenge","content":"v","ttl":60}}`))
	}))
	defer srv.Close()

	rec, err := New(srv.URL+"/", "drapi_x", "ua/1").CreateTXT(context.Background(), "example.com", "_acme-challenge", "v", 60)
	if err != nil {
		t.Fatal(err)
	}
	if rec.ID != "42" {
		t.Fatalf("id = %q", rec.ID)
	}
	if gotAuth != "Bearer drapi_x" || gotUA != "ua/1" || gotPath != "/api/v1/dns/example.com/records" {
		t.Fatalf("auth=%q ua=%q path=%q", gotAuth, gotUA, gotPath)
	}
	if gotBody["type"] != "TXT" || gotBody["name"] != "_acme-challenge" || gotBody["content"] != "v" || gotBody["ttl"] != float64(60) {
		t.Fatalf("body = %v", gotBody)
	}
}
