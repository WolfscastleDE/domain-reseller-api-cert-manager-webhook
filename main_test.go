//go:build conformance

package main

import (
	"os"
	"testing"

	acmetest "github.com/cert-manager/cert-manager/test/acme"
)

// TestRunsSuite runs cert-manager's DNS-01 conformance suite against the real
// API. It needs a zone with managed DNS enabled in a live (non-sandbox)
// account, the Kubernetes envtest binaries, and:
//
//	TEST_ZONE_NAME=example.com. DRAPI_API_KEY=drapi_… make test-conformance
//
// The build tag keeps it out of "go test ./...": the cert-manager test
// package panics at init without the envtest binaries.
func TestRunsSuite(t *testing.T) {
	zone := os.Getenv("TEST_ZONE_NAME")
	if zone == "" {
		t.Skip("TEST_ZONE_NAME not set; skipping conformance suite")
	}
	fixture := acmetest.NewFixture(newSolver(),
		acmetest.SetResolvedZone(zone),
		acmetest.SetAllowAmbientCredentials(false),
		acmetest.SetManifestPath("testdata/domain-reseller-api"),
		acmetest.SetUseAuthoritative(false),
		acmetest.SetDNSServer("1.1.1.1:53"),
	)
	fixture.RunConformance(t)
}
