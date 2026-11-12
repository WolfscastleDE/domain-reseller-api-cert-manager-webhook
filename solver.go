package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	acme "github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	cmmeta "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"

	"github.com/WolfcastleDE/domain-reseller-api-cert-manager-webhook/internal/api"
)

// SolverName is referenced as solverName in the Issuer config.
const SolverName = "domain-reseller-api"

const (
	defaultTTL = 60
	minTTL     = 60
	maxTTL     = 86400
)

// version is set at build time via -ldflags "-X main.version=…".
var version = "dev"

// Config is the solver config inside the Issuer/ClusterIssuer:
//
//	webhook:
//	  groupName: acme.domain-reseller-api.de
//	  solverName: domain-reseller-api
//	  config:
//	    apiKeySecretRef:
//	      name: domain-reseller-api
//	      key: api-key
type Config struct {
	// APIKeySecretRef points to the Secret holding the API key (drapi_…). The
	// Secret is read from the Issuer's namespace, or for a ClusterIssuer from
	// cert-manager's cluster resource namespace.
	APIKeySecretRef cmmeta.SecretKeySelector `json:"apiKeySecretRef"`
	// APIURL overrides the API base URL (default https://domain-reseller-api.de).
	APIURL string `json:"apiUrl,omitempty"`
	// TTL of the challenge record in seconds (60–86400, default 60).
	TTL int `json:"ttl,omitempty"`
	// Zone overrides the zone (the domain in the account) the record is created
	// in. By default it is the zone cert-manager resolved via SOA lookup.
	Zone string `json:"zone,omitempty"`
}

// secretGetter reads a key from a Secret; swappable in tests.
type secretGetter func(ctx context.Context, namespace, name, key string) (string, error)

// clientFactory builds the API client; swappable in tests.
type clientFactory func(baseURL, apiKey string) dnsAPI

type dnsAPI interface {
	ListRecords(ctx context.Context, domain string) ([]api.Record, error)
	CreateTXT(ctx context.Context, domain, name, content string, ttl int) (api.Record, error)
	DeleteRecord(ctx context.Context, domain, id string) error
}

type solver struct {
	getSecret secretGetter
	newClient clientFactory
	timeout   time.Duration
}

func newSolver() *solver {
	return &solver{
		newClient: func(baseURL, apiKey string) dnsAPI {
			return api.New(baseURL, apiKey, "cert-manager-webhook-domain-reseller-api/"+version)
		},
		timeout: 60 * time.Second,
	}
}

func (s *solver) Name() string { return SolverName }

func (s *solver) Initialize(kubeClientConfig *rest.Config, _ <-chan struct{}) error {
	if s.getSecret != nil {
		return nil // injected (tests)
	}
	cl, err := kubernetes.NewForConfig(kubeClientConfig)
	if err != nil {
		return fmt.Errorf("creating kubernetes client: %w", err)
	}
	s.getSecret = func(ctx context.Context, namespace, name, key string) (string, error) {
		sec, err := cl.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return "", fmt.Errorf("reading secret %s/%s: %w", namespace, name, err)
		}
		v, ok := sec.Data[key]
		if !ok {
			return "", fmt.Errorf("secret %s/%s has no key %q", namespace, name, key)
		}
		return string(v), nil
	}
	return nil
}

// Present creates the challenge TXT record. It is idempotent: an existing
// record with the same name and value is left alone, and other TXT records on
// the same name (e.g. a parallel wildcard + apex challenge) are not touched.
func (s *solver) Present(ch *acme.ChallengeRequest) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()

	t, err := s.target(ctx, ch)
	if err != nil {
		return err
	}
	records, err := t.client.ListRecords(ctx, t.zone)
	if err != nil {
		return t.wrap("listing records", err)
	}
	for _, r := range records {
		if t.matches(r) {
			klog.InfoS("challenge record already present", "zone", t.zone, "name", t.name, "id", r.ID)
			return nil
		}
	}
	rec, err := t.client.CreateTXT(ctx, t.zone, t.name, ch.Key, t.ttl)
	if err != nil {
		return t.wrap("creating TXT record", err)
	}
	klog.InfoS("challenge record created", "zone", t.zone, "name", t.name, "id", rec.ID)
	return nil
}

// CleanUp deletes exactly the TXT record(s) carrying this challenge's key.
func (s *solver) CleanUp(ch *acme.ChallengeRequest) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()

	t, err := s.target(ctx, ch)
	if err != nil {
		return err
	}
	records, err := t.client.ListRecords(ctx, t.zone)
	if err != nil {
		if errors.Is(err, api.ErrNotFound) {
			// Zone is gone, so is the record.
			return nil
		}
		return t.wrap("listing records", err)
	}
	var errs []error
	for _, r := range records {
		if !t.matches(r) {
			continue
		}
		if err := t.client.DeleteRecord(ctx, t.zone, r.ID); err != nil {
			errs = append(errs, t.wrap("deleting TXT record "+r.ID, err))
			continue
		}
		klog.InfoS("challenge record deleted", "zone", t.zone, "name", t.name, "id", r.ID)
	}
	return errors.Join(errs...)
}

type target struct {
	client dnsAPI
	zone   string
	name   string
	key    string
	ttl    int
}

func (t *target) matches(r api.Record) bool {
	return strings.EqualFold(r.Type, "TXT") &&
		sameName(r.Name, t.name, t.zone) &&
		unquote(r.Content) == t.key
}

func (t *target) wrap(op string, err error) error {
	if errors.Is(err, api.ErrNotFound) {
		return fmt.Errorf("%s in zone %s: %w (the zone must exist with managed DNS enabled in the account of this API key; set config.zone if the record belongs to a parent zone)", op, t.zone, err)
	}
	return fmt.Errorf("%s in zone %s: %w", op, t.zone, err)
}

func (s *solver) target(ctx context.Context, ch *acme.ChallengeRequest) (*target, error) {
	cfg, err := loadConfig(ch.Config)
	if err != nil {
		return nil, err
	}
	if s.getSecret == nil {
		return nil, errors.New("solver not initialized")
	}
	key, err := s.getSecret(ctx, ch.ResourceNamespace, cfg.APIKeySecretRef.Name, cfg.APIKeySecretRef.Key)
	if err != nil {
		return nil, err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, fmt.Errorf("api key in secret %s/%s is empty", ch.ResourceNamespace, cfg.APIKeySecretRef.Name)
	}

	zone := normalizeName(cfg.Zone)
	if zone == "" {
		zone = normalizeName(ch.ResolvedZone)
	}
	fqdn := normalizeName(ch.ResolvedFQDN)
	if zone == "" || fqdn == "" {
		return nil, fmt.Errorf("challenge has no resolved zone/FQDN (zone=%q fqdn=%q)", ch.ResolvedZone, ch.ResolvedFQDN)
	}
	name, err := relativeName(fqdn, zone)
	if err != nil {
		return nil, err
	}
	return &target{
		client: s.newClient(cfg.APIURL, key),
		zone:   zone,
		name:   name,
		key:    ch.Key,
		ttl:    cfg.TTL,
	}, nil
}

func loadConfig(raw *extapi.JSON) (Config, error) {
	var cfg Config
	if raw == nil || len(raw.Raw) == 0 {
		return cfg, errors.New("missing solver config: apiKeySecretRef is required")
	}
	if err := json.Unmarshal(raw.Raw, &cfg); err != nil {
		return cfg, fmt.Errorf("decoding solver config: %w", err)
	}
	if cfg.APIKeySecretRef.Name == "" {
		return cfg, errors.New("solver config: apiKeySecretRef.name is required")
	}
	if cfg.APIKeySecretRef.Key == "" {
		cfg.APIKeySecretRef.Key = "api-key"
	}
	switch {
	case cfg.TTL == 0:
		cfg.TTL = defaultTTL
	case cfg.TTL < minTTL || cfg.TTL > maxTTL:
		return cfg, fmt.Errorf("solver config: ttl must be between %d and %d", minTTL, maxTTL)
	}
	return cfg, nil
}

func normalizeName(s string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), "."))
}

// relativeName turns _acme-challenge.www.example.com into _acme-challenge.www
// for zone example.com; the apex becomes "@".
func relativeName(fqdn, zone string) (string, error) {
	if fqdn == zone {
		return "@", nil
	}
	if !strings.HasSuffix(fqdn, "."+zone) {
		return "", fmt.Errorf("challenge record %s is not inside zone %s", fqdn, zone)
	}
	return strings.TrimSuffix(fqdn, "."+zone), nil
}

// sameName compares a record name from the API (relative, "@" for apex, but
// tolerate FQDNs and a trailing dot) with the relative challenge name.
func sameName(apiName, want, zone string) bool {
	n := normalizeName(apiName)
	if n == "" {
		n = "@"
	}
	if n == zone {
		n = "@"
	} else if strings.HasSuffix(n, "."+zone) {
		n = strings.TrimSuffix(n, "."+zone)
	}
	return n == want
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}
