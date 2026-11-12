// Package api is a minimal client for the DNS endpoints of the Domain Reseller
// API (https://domain-reseller-api.de/dokumentation) — just what an ACME
// DNS-01 solver needs: list, create and delete records of a managed zone.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultBaseURL is the production API. Sandbox mode is a property of the API
// key, not of the URL.
const DefaultBaseURL = "https://domain-reseller-api.de"

// ErrNotFound is returned when the API reports the zone as unknown to the account.
var ErrNotFound = errors.New("domain not found")

// Record is a DNS record as returned by GET /api/v1/dns/{domain}. Name is
// relative to the zone; the apex is "@".
type Record struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
}

// Client talks to the Domain Reseller API with a bearer API key.
type Client struct {
	BaseURL   string
	APIKey    string
	UserAgent string
	HTTP      *http.Client
}

// New returns a client with sane defaults; an empty baseURL means production.
func New(baseURL, apiKey, userAgent string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{
		BaseURL:   strings.TrimRight(baseURL, "/"),
		APIKey:    apiKey,
		UserAgent: userAgent,
		HTTP:      &http.Client{Timeout: 30 * time.Second},
	}
}

// envelope is the response shape of every endpoint. Business errors come back
// as HTTP 200 with success=false, so the status code alone is not enough.
type envelope struct {
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// APIError carries the HTTP status and the API's error text.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	if e.Status != 0 && e.Status != http.StatusOK {
		return fmt.Sprintf("domain reseller api: HTTP %d: %s", e.Status, e.Message)
	}
	return "domain reseller api: " + e.Message
}

func (e *APIError) Is(target error) bool {
	return target == ErrNotFound && (e.Status == http.StatusNotFound ||
		strings.Contains(strings.ToLower(e.Message), "domain not found"))
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("domain reseller api: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("domain reseller api: reading response: %w", err)
	}

	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 200 {
			msg = msg[:200] + "…"
		}
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return &APIError{Status: resp.StatusCode, Message: msg}
	}
	if resp.StatusCode >= 300 || !env.Success {
		// 401/403 put the reason in message ("…lacks the required permission scope…").
		msg := env.Error
		if env.Message != "" && env.Message != msg {
			if msg != "" {
				msg += ": "
			}
			msg += env.Message
		}
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return &APIError{Status: resp.StatusCode, Message: msg}
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("domain reseller api: decoding %s %s: %w", method, path, err)
		}
	}
	return nil
}

// ListRecords returns all records of the managed zone of domain.
func (c *Client) ListRecords(ctx context.Context, domain string) ([]Record, error) {
	var data struct {
		Records []Record `json:"records"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/dns/"+url.PathEscape(domain), nil, &data); err != nil {
		return nil, err
	}
	return data.Records, nil
}

// CreateTXT adds a TXT record; name is relative to the zone ("@" for the apex).
func (c *Client) CreateTXT(ctx context.Context, domain, name, content string, ttl int) (Record, error) {
	body := map[string]any{"type": "TXT", "name": name, "content": content, "ttl": ttl}
	var rec Record
	err := c.do(ctx, http.MethodPost, "/api/v1/dns/"+url.PathEscape(domain)+"/records", body, &rec)
	return rec, err
}

// DeleteRecord removes a record by ID.
func (c *Client) DeleteRecord(ctx context.Context, domain, id string) error {
	return c.do(ctx, http.MethodDelete,
		"/api/v1/dns/"+url.PathEscape(domain)+"/records/"+url.PathEscape(id), nil, nil)
}
