# Architecture

This page is a short map of how netweather runs in Azure. Production runs
netweather and one Tor sidecar in Docker Compose on the Arm VM, behind a Caddy
edge on the main VM. The main VM is the k3s server VM created by Terraform,
which keeps the public IP. The Arm VM is the agent VM created by the same
module, which has no public IP. The k3s manifests in `deploy/k8s` and the k3s
server are kept as the rollback path. The deeper docs linked at the end cover
each part in detail.

Cloud apply (`terraform apply` and `terraform destroy`), DNS changes, secret
creation, and production deploys are maintainer actions.

## Current production layout

- **App host:** the Arm VM runs `netweather` and one client-only `tor`
  sidecar from [`deploy/arm/docker-compose.yml`](../deploy/arm/docker-compose.yml).
  The install directory is `/opt/netweather`, the SQLite database is under
  `/opt/netweather/data`, and `/opt/netweather/.env` (mode 600) holds
  `NETWEATHER_UI_TOKEN`. The Arm VM has no public IP. Port 2600 is published
  only on loopback and on the private VNet address.
- **TLS edge:** the main VM keeps the public IP. A Caddy edge proxy there,
  configured in the separate oobir repository under `deploy/azure-compose`,
  terminates TLS for `<public-host>` and forwards plain HTTP over the private
  VNet to the Arm VM on port 2600.
- **Monitoring:** Prometheus runs in Compose on the main VM and scrapes
  `/metrics` on the Arm VM over the VNet with the bearer token.
- **Deploys:** the `azure-production` environment variable `DEPLOY_TARGET`
  is `azure-arm`, and `AZURE_ARM_VM_NAME` names the Arm VM.

See [`../deploy/azure/README.md`](../deploy/azure/README.md) and
[`MIGRATION_ARM.md`](MIGRATION_ARM.md) for the move from k3s, and
[`MIGRATION_ARM.md`](MIGRATION_ARM.md) sections 11 and 12 for the rollback to
k3s and the k3s server.

## Request path

```mermaid
flowchart LR
  User[Browser or uptime check] -->|DNS lookup| DNS[DNS A record for public host]
  DNS -.->|resolves to| Caddy[Caddy edge on main VM, TLS]
  User -->|HTTPS 443| Caddy
  Caddy -->|plain HTTP over private VNet, port 2600| App[netweather container on Arm VM]
  App --- Tor[tor sidecar, shared network namespace]
  App --> Data[(SQLite in /opt/netweather/data)]
  Prom[Prometheus on main VM] -->|GET /metrics with bearer token| App
```

On the k3s rollback path, [`MIGRATION_ARM.md`](MIGRATION_ARM.md) section 11
points the Caddy edge back at the k3s Ingress, so the browser still reaches
Caddy on the main VM, and Caddy forwards to the k3s Ingress. The Ingress
`netweather` routes the host to the Service `netweather` (ClusterIP, port
80), which forwards to the named port `http` (2600) of the pod. Before the
Caddy edge existed, DNS pointed straight at the public IP of the k3s server,
where Traefik terminated TLS on entrypoint `websecure`.

## Image build and publish

[`.github/workflows/release.yml`](../.github/workflows/release.yml) runs on
`v*` tags. It builds the multi-arch (`linux/amd64`, `linux/arm64`)
netweather image, pushes it to GHCR as `<version>` and `latest`, signs it
keyless with cosign, and attaches an SBOM and provenance. It also builds a
debug image and the `netweather-tor` image (job `tor-image`). A successful
release starts the deploy workflow.

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) publishes an
unsigned CI image tagged `sha-<commit>` and `main` on pushes to `main`.
See [`IMAGE.md`](IMAGE.md) section 6.1.

## Azure resource group and VMs

[`deploy/azure/terraform`](../deploy/azure/terraform) creates the resource
group `netweather-rg`, a virtual network and subnet, a network security group
(SSH only from `ssh_allowed_cidr`, HTTP 80 and HTTPS 443), one public IP, the
k3s server VM, and the agent VM or VMs. The server cloud-init template
[`cloud_init.yaml.tftpl`](../deploy/azure/terraform/cloud_init.yaml.tftpl)
installs k3s, creates the `netweather-auth` Secret
if it is missing, downloads and applies the `deploy/k8s` manifests, and pins
the app pod to the Arm agent with a `nodeSelector`. The Arm VM that runs
production Compose is the agent VM this module created.

[`.github/workflows/azure_k3s.yml`](../.github/workflows/azure_k3s.yml) only
validates: `terraform fmt` and `terraform validate`, kubeconform on the
manifests, Helm lint and template, and the monitoring checks. It never applies
and uses no Azure credentials.

## k3s, Traefik, Ingress, and TLS (rollback path)

k3s runs on the server VM, with the Arm VM as its agent while k3s is in use.
Traefik is the k3s ingress controller.
[`deploy/k8s/traefik-config.yaml`](../deploy/k8s/traefik-config.yaml) is a
`HelmChartConfig` that enables the Let's Encrypt ACME resolver
`letsencrypt` with the HTTP-01 challenge on entrypoint `web`, stores
certificates in `/data/acme.json`, and turns on persistence. The Ingress
[`deploy/k8s/ingress.yaml`](../deploy/k8s/ingress.yaml) asks for that
resolver on entrypoint `websecure`. DNS uses one A record per app; see
[`../deploy/DOMAINS.md`](../deploy/DOMAINS.md). In production today, TLS is
terminated by the Caddy edge instead. While the rollback window is open, a
rollback to k3s keeps the Caddy edge in front and points it at the k3s Ingress
([`MIGRATION_ARM.md`](MIGRATION_ARM.md) section 11), so Traefik then receives
the request from Caddy rather than straight from the browser.

## Deployment, Service, PVC, Secret, and probes (rollback path)

All objects are in namespace `netweather`.

- **Deployment** [`deploy/k8s/deployment.yaml`](../deploy/k8s/deployment.yaml):
  `replicas: 1`, strategy `Recreate`. The `netweather` container listens
  on port `http` (2600), stores data in `/data`, and sets
  `NETWEATHER_METRICS=true`, `NETWEATHER_TOR=true`, and
  `NETWEATHER_TOR_SOCKS` pointing at the sidecar on loopback. The `tor` sidecar shares the pod
  network namespace. `imagePullPolicy: IfNotPresent`, so always deploy a
  specific version tag.
- **Service** [`deploy/k8s/service.yaml`](../deploy/k8s/service.yaml):
  `ClusterIP`, port 80 to `targetPort: http`.
- **PVC** (PersistentVolumeClaim)
  [`deploy/k8s/pvc.yaml`](../deploy/k8s/pvc.yaml):
  `netweather-data`, 1Gi, `ReadWriteOnce`, mounted at `/data`. `/tmp`
  is an `emptyDir`.
- **UI token Secret:** `netweather-auth`, key `token`, read by
  `NETWEATHER_UI_TOKEN` through a `secretKeyRef`. See
  [`SECRETS.md`](SECRETS.md).
- **Probes:** `startupProbe`, `readinessProbe`, and `livenessProbe` all
  send HTTP GET `/healthz` to port `http`. See the probe section of
  [`../deploy/azure/README.md`](../deploy/azure/README.md).

The Helm chart [`deploy/helm/netweather`](../deploy/helm/netweather) is a
reference renderer of the same objects. Cloud-init does not use it.

## Deploy workflow

```mermaid
flowchart TD
  Tag[Push v* tag] --> Release[release.yml builds, signs, pushes to GHCR]
  Release -->|workflow_run on success| Deploy[deploy-azure.yml]
  Manual[workflow_dispatch with version] --> Deploy
  Deploy --> Gate{azure-production approval}
  Gate -->|approved, OIDC login| Target{DEPLOY_TARGET}
  Target -->|azure-arm, current| Arm[az vm run-command on Arm VM: deploy/arm/deploy.sh]
  Target -->|azure-k3s, rollback path| K3s[az vm run-command on k3s server: set image]
  Arm --> Check{output has deploy: OK}
  K3s --> Check
  Check -->|yes| Ok[workflow succeeds]
  Check -->|no| Bad[workflow fails]
```

[`.github/workflows/deploy-azure.yml`](../.github/workflows/deploy-azure.yml)
starts manually with `workflow_dispatch` and a `version` input, or from
`workflow_run` after the release workflow completes successfully. The job
uses the `azure-production` environment, so the maintainer approves it
first. It uses concurrency group `deploy-azure-production`, permissions
`contents: read` and `id-token: write`, and signs in to Azure with OIDC
using the variables `AZURE_CLIENT_ID`, `AZURE_TENANT_ID`, and
`AZURE_SUBSCRIPTION_ID`. It reads no secrets. The "Azure role scope" section
of [`SECRETS.md`](SECRETS.md) describes that role as assigned only on the
server VM; the current `azure-arm` path runs `az vm run-command` on the Arm
VM, so a maintainer diagnosing an authorization failure checks which VM the
role is assigned to. `DEPLOY_TARGET` selects
`azure-k3s` (the workflow default when the variable is unset) or
`azure-arm`.

- **`azure-arm` (current):** the workflow resolves the manifest digest of
  both images from GHCR and sends
  [`deploy/arm/deploy.sh`](../deploy/arm/deploy.sh) to the Arm VM with
  `az vm run-command`. The script pins the digests in `.env`, pulls, starts
  Compose, and waits until the local and public `/healthz` report
  `"status":"ok"` and the release version. On failure it restores the
  previous pinned digests. After success it keeps the newest three images of
  each repository.
- **`azure-k3s` (rollback path):** `az vm run-command` on the server VM
  runs `sudo k3s kubectl -n netweather set image deployment/netweather` for
  both containers with the version tag, waits with
  `rollout status --timeout=180s`, checks that the public `/healthz`
  contains `"status":"ok"`, and prints `deploy: OK`. On `main` this path
  has no automatic rollback.

`az vm run-command` does not return the remote exit code, so both paths fail
the workflow run when the output lacks the exact line `deploy: OK`. See
[`SECRETS.md`](SECRETS.md) for the OIDC identity and role scope.

## Health, metrics, and uptime

`/healthz` needs no authentication and returns JSON with `"status":"ok"`,
`version`, `commit`, and `uptime_s`. It is liveness only and does not
read the store (`handleHealthz` in
[`../internal/api/api.go`](../internal/api/api.go)). The release image has no
shell; the binary provides subcommands such as `healthcheck` and `backup`.

`/metrics` is served on port 2600, enabled by `NETWEATHER_METRICS=true`,
and requires `Authorization: Bearer` with the UI token. In production,
Prometheus in Compose on the main VM scrapes it. The alerts are
`NetweatherDown`, `NetweatherHealthzFailing` (a blackbox probe, an external
HTTP check, of `/healthz` in the Compose layout),
`NetweatherIncidentsOpenRising`, and `NetweatherFeedStale`.
[`RUNBOOK.md`](RUNBOOK.md) covers a failed scrape and
a failed uptime check. `NetweatherIncidentsOpenRising` and
`NetweatherFeedStale` describe the data the app collects rather than whether
it answers; their definitions are in [`MONITORING.md`](MONITORING.md), and
investigating them is a maintainer task.
[`deploy/k8s/monitoring/servicemonitor.yaml`](../deploy/k8s/monitoring/servicemonitor.yaml)
and
[`deploy/k8s/monitoring/prometheusrule.yaml`](../deploy/k8s/monitoring/prometheusrule.yaml) are
kept for the k3s rollback and are not applied in production.

[`.github/workflows/uptime.yml`](../.github/workflows/uptime.yml) runs every
15 minutes and on `workflow_dispatch`. It requests the public `/healthz`
with no credentials and fails on any status other than 200. GitHub emails the
repository owners when a scheduled run fails. GitHub can delay scheduled runs
and pauses scheduled workflows after 60 days without repository activity. See
[`MONITORING.md`](MONITORING.md).

## Related documents

- [`DESIGN.md`](DESIGN.md): application architecture, storage, deployment
- [`IMAGE.md`](IMAGE.md): image build, hardening, supply chain
- [`NETWORKING.md`](NETWORKING.md): container networking and exposure
- [`THREAT_MODEL.md`](THREAT_MODEL.md): risks and the operator runbook in section 8
- [`SECRETS.md`](SECRETS.md): OIDC deploy path, UI token rotation, Terraform state
- [`MONITORING.md`](MONITORING.md): metrics, alerts, uptime check
- [`MIGRATION_ARM.md`](MIGRATION_ARM.md): move from k3s to Arm Compose, rollback to k3s
- [`../deploy/azure/README.md`](../deploy/azure/README.md): Azure hosts, Terraform, bootstrap
- [`../deploy/DOMAINS.md`](../deploy/DOMAINS.md): DNS records and HTTPS
- [`RUNBOOK.md`](RUNBOOK.md): first response and incident procedures
