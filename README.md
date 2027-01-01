# cert-manager webhook for the Domain Reseller API

An ACME **DNS-01** solver for [cert-manager](https://cert-manager.io) that
publishes challenge records in the managed DNS of the
[Domain Reseller API](https://domain-reseller-api.de) by Wolfscastle. Use it to
get Let's Encrypt (or any ACME CA) certificates — including **wildcards** — for
domains whose zone is hosted on `ns1/ns2.domain-reseller-api.de`, without
exposing anything over HTTP.

API documentation: <https://domain-reseller-api.de/dokumentation>

Deutsche Anleitung: [weiter unten](#deutsch).

## Features

- Wildcard and multi-SAN certificates (parallel challenges on the same name are kept apart)
- Works with domains registered here **and** with standalone zones for domains registered elsewhere
- CNAME delegation of `_acme-challenge` (`cnameStrategy: Follow`) — validate any domain without moving its DNS
- Idempotent: retries never create duplicate records; cleanup deletes only the record of its own challenge
- API key from a Kubernetes Secret, namespaced `Issuer` and `ClusterIssuer`
- Multi-arch image (amd64/arm64), distroless, non-root, read-only root filesystem
- Helm chart (OCI) and a plain manifest for `kubectl apply`

## Requirements

- Kubernetes ≥ 1.27 with [cert-manager](https://cert-manager.io/docs/installation/) ≥ 1.12
- An account at [domain-reseller-api.de](https://domain-reseller-api.de) with an **API key**.
  Least privilege: a key restricted to `dns:write` is enough.
- Managed DNS enabled for the zone — either a domain registered/transferred here
  (`POST /api/v1/dns/{domain}/enable`, or *DNS → Managed DNS* in the panel) or a
  standalone zone (`POST /api/v1/dns/zones`) whose nameservers are delegated to
  `ns1.domain-reseller-api.de` / `ns2.domain-reseller-api.de`.

> **Sandbox keys** work against the API, but sandbox records are never
> published in public DNS, so an ACME CA cannot validate them. Use a live key.

## Installation

### Helm (recommended)

```sh
helm install cert-manager-webhook-domain-reseller-api \
  oci://ghcr.io/wolfscastlede/charts/cert-manager-webhook-domain-reseller-api \
  --namespace cert-manager
```

Install it into the namespace cert-manager runs in. Important values:

| Value | Default | Purpose |
|---|---|---|
| `groupName` | `acme.domain-reseller-api.de` | API group; must match `groupName` in the issuer |
| `certManager.namespace` | `cert-manager` | Namespace of cert-manager (RBAC + Secret access for `ClusterIssuer`) |
| `certManager.serviceAccountName` | `cert-manager` | cert-manager's service account |
| `secretNamespaces` | `[]` | Extra namespaces with API key Secrets for namespaced `Issuer`s |

### Without Helm

Every [release](https://github.com/WolfscastleDE/domain-reseller-api-cert-manager-webhook/releases/latest)
ships `cert-manager-webhook-domain-reseller-api-<version>.yaml`, rendered for the
`cert-manager` namespace:

```sh
kubectl apply -f cert-manager-webhook-domain-reseller-api-<version>.yaml
```

## Configuration

### 1. Store the API key

```sh
kubectl -n cert-manager create secret generic domain-reseller-api \
  --from-literal=api-key=drapi_xxxxxxxxxxxxxxxx
```

### 2. Create a ClusterIssuer

```yaml
apiVersion: cert-manager.io/v1
kind: ClusterIssuer
metadata:
  name: letsencrypt
spec:
  acme:
    server: https://acme-v02.api.letsencrypt.org/directory
    email: admin@example.com
    privateKeySecretRef:
      name: letsencrypt-account
    solvers:
      - dns01:
          webhook:
            groupName: acme.domain-reseller-api.de
            solverName: domain-reseller-api
            config:
              apiKeySecretRef:
                name: domain-reseller-api
                key: api-key
```

For a `ClusterIssuer` the Secret is read from cert-manager's *cluster resource
namespace* (`cert-manager` by default).

### 3. Request a certificate

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: example-com
  namespace: default
spec:
  secretName: example-com-tls
  issuerRef:
    kind: ClusterIssuer
    name: letsencrypt
  dnsNames:
    - example.com
    - "*.example.com"
```

Or let cert-manager create it from an Ingress with
`cert-manager.io/cluster-issuer: letsencrypt`.

### Solver config reference

| Field | Required | Default | Description |
|---|---|---|---|
| `apiKeySecretRef.name` | yes | — | Secret holding the API key |
| `apiKeySecretRef.key` | no | `api-key` | Key inside the Secret |
| `apiUrl` | no | `https://domain-reseller-api.de` | API base URL; only change when instructed |
| `ttl` | no | `60` | TTL of the challenge record (60–86400 s) |
| `zone` | no | resolved by cert-manager | Zone (domain in your account) to write to, e.g. when cert-manager resolves a delegated subzone that is not in your account |

### Namespaced Issuer

A namespaced `Issuer` reads the Secret from its own namespace. Let the webhook
read Secrets there:

```sh
helm upgrade cert-manager-webhook-domain-reseller-api \
  oci://ghcr.io/wolfscastlede/charts/cert-manager-webhook-domain-reseller-api \
  --namespace cert-manager --reuse-values --set 'secretNamespaces={team-a}'
```

### Domains with DNS elsewhere (CNAME delegation)

Agencies often cannot move a customer's DNS. Delegate only the challenge:

1. Create one standalone zone you control here, e.g. `acme.agency.example`
   (`POST /api/v1/dns/zones`), and delegate it to our nameservers.
2. At the customer's DNS provider, once:
   `_acme-challenge.customer.com. CNAME customer.com.acme.agency.example.`
3. Tell cert-manager to follow CNAMEs:

```yaml
solvers:
  - selector:
      dnsZones: [customer.com]
    dns01:
      cnameStrategy: Follow
      webhook:
        groupName: acme.domain-reseller-api.de
        solverName: domain-reseller-api
        config:
          apiKeySecretRef:
            name: domain-reseller-api
```

cert-manager then writes the TXT record into `acme.agency.example`, and the
customer's zone never needs API access.

## Troubleshooting

```sh
kubectl get challenges -A
kubectl describe challenge -n <ns> <name>
kubectl logs -n cert-manager deploy/cert-manager-webhook-domain-reseller-api
```

| Message | Cause |
|---|---|
| `domain not found … managed DNS` | The zone is not in the account of this API key, or managed DNS is not enabled. Check the resolved zone in the message; set `config.zone` for subzones. |
| `HTTP 401` | Invalid or revoked API key, or the Secret contains the wrong value. |
| `HTTP 403` | The key lacks the `dns:write` scope. |
| `reading secret …: forbidden` | The webhook may not read Secrets in that namespace — add it to `secretNamespaces`. |
| `HTTP 429` | Rate limit; cert-manager retries automatically. |
| Challenge stays *pending* while the record exists | Propagation/caching. cert-manager checks via public resolvers; see `--dns01-recursive-nameservers` on cert-manager. |

## Development

```sh
make test          # unit tests against a fake API
make vet
make chart-lint    # needs helm
make image VERSION=dev
```

cert-manager's DNS-01 conformance suite runs against the real API (live key,
managed DNS enabled for the zone, downloads the envtest binaries):

```sh
TEST_ZONE_NAME=example.com. DRAPI_API_KEY=drapi_xxx make test-conformance
```

Releases are cut automatically from `main` using conventional commits
(`feat:` → minor, `fix:` → patch); each release publishes the image to
`ghcr.io/wolfscastlede/cert-manager-webhook-domain-reseller-api`, the chart to
`oci://ghcr.io/wolfscastlede/charts` and the static manifest as a release asset.

## License

MIT, see [LICENSE](LICENSE).

---

## Deutsch

ACME-DNS-01-Webhook für [cert-manager](https://cert-manager.io), der die
Challenge-Records im Managed DNS der [Domain Reseller API](https://domain-reseller-api.de)
von Wolfscastle anlegt. Damit bekommst du Let's-Encrypt-Zertifikate, auch
**Wildcards**, für alle Zonen auf `ns1/ns2.domain-reseller-api.de`.

**Voraussetzungen:** cert-manager ≥ 1.12, ein API-Key (Scope `dns:write`
reicht) und Managed DNS für die Zone: entweder eine hier registrierte Domain
oder eine Standalone-Zone (`POST /api/v1/dns/zones`) für Domains bei einem
anderen Registrar. Sandbox-Keys funktionieren mit der API, Sandbox-Records
landen aber nicht im öffentlichen DNS und lassen sich deshalb nicht validieren.

**Installation:**

```sh
helm install cert-manager-webhook-domain-reseller-api \
  oci://ghcr.io/wolfscastlede/charts/cert-manager-webhook-domain-reseller-api \
  --namespace cert-manager

kubectl -n cert-manager create secret generic domain-reseller-api \
  --from-literal=api-key=drapi_xxxxxxxxxxxxxxxx
```

Danach im `ClusterIssuer` als Solver eintragen (siehe [Beispiel oben](#2-create-a-clusterissuer)):
`groupName: acme.domain-reseller-api.de`, `solverName: domain-reseller-api`,
`config.apiKeySecretRef.name: domain-reseller-api`.

**Für Agenturen:** Liegt das DNS eines Kunden woanders, reicht ein einmaliger
CNAME von `_acme-challenge.kunde.de` auf eine eigene Zone hier und
`cnameStrategy: Follow` im Solver (siehe
[CNAME-Delegation](#domains-with-dns-elsewhere-cname-delegation)).

Ohne Helm: das YAML-Manifest aus dem
[neuesten Release](https://github.com/WolfscastleDE/domain-reseller-api-cert-manager-webhook/releases/latest)
per `kubectl apply -f` einspielen.
