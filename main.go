// Command webhook is a cert-manager ACME DNS-01 webhook solver for the managed
// DNS of the Domain Reseller API (https://domain-reseller-api.de).
package main

import (
	"os"

	"github.com/cert-manager/cert-manager/pkg/acme/webhook/cmd"
)

// DefaultGroupName is the API group the webhook registers with the Kubernetes
// API server. It must match groupName in the Issuer's webhook solver config.
const DefaultGroupName = "acme.domain-reseller-api.de"

func main() {
	groupName := os.Getenv("GROUP_NAME")
	if groupName == "" {
		groupName = DefaultGroupName
	}
	cmd.RunWebhookServer(groupName, newSolver())
}
