# Runbook

This page is the first-response and incident runbook for netweather in Azure.
It covers the current production layout (Docker Compose on the Arm VM behind
the Caddy edge on the main VM) and the k3s rollback path. The main VM is the
k3s server VM, which keeps the public IP; the Arm VM is the agent VM, which has
no public IP. See [`ARCHITECTURE.md`](ARCHITECTURE.md) for the components named
here.

`<public-host>` is the public host name of the site. To find it, read the host
in `HEALTHZ_URL` in
[`.github/workflows/uptime.yml`](../.github/workflows/uptime.yml), or the
`netweather` A record described in
[`../deploy/DOMAINS.md`](../deploy/DOMAINS.md). `<run-id>` is the ID of a
workflow run, shown in the ID column of `gh run list`.

Never paste tokens, keys, or the contents of environment files into logs, CI,
issues, or chat.

Cloud apply (`terraform apply` and `terraform destroy`), DNS changes, secret
creation, and production deploys are maintainer actions. Every command below is
read-only except the `rollout undo` command under
[Rollout and rollback](#rollout-and-rollback), which changes the cluster and is
a maintainer action. Commands marked **maintainer step** run on a host, which a
volunteer without host access cannot do; record the symptom and hand it to the
maintainer instead.

The Arm VM has no public IP, and its bootstrap closes inbound SSH, so a
maintainer runs commands on it with `az vm run-command invoke` (or the Run
command page in the Azure portal) after signing in with `az login`. The main
VM, which is the k3s server, is reached over SSH from an address allowed by
`ssh_allowed_cidr`; `terraform output -raw ssh_command` prints that command.

Commands that use `gh` assume you are in a clone of this repository and are
signed in with `gh auth login`. The public checks use `curl` and `openssl`,
and the DNS check uses `dig` (from the `dnsutils` or `bind-utils` package).

## First response

**Symptom:** an alert, a failed uptime run, or a report that the site is down,
slow, or shows a browser warning.

**First command:**

```sh
curl -sS -o /dev/null -w '%{http_code}\n' https://<public-host>/healthz
```

**Expected result:** `200`.

**Escalation:** if the result is not `200`, or `curl` reports a connection
or TLS error, run the checks in [Health checks](#health-checks) and
[Certificate renewal](#certificate-renewal), note the time and the output, and
tell the maintainer. Do not deploy, restart, change DNS, or run Terraform.

## Health checks

**Symptom:** you need to confirm that the service answers and which release is
running, for example before or after a deploy.

**First command:**

```sh
curl -fsS https://<public-host>/healthz
```

**Expected result:** JSON with `"status":"ok"`, plus `version`, `commit`,
and `uptime_s`. `version` is the running release.

**Escalation:** `/healthz` is liveness only and does not read the store
(`handleHealthz` in [`../internal/api/api.go`](../internal/api/api.go)), so
it can be `ok` while the UI or API fails. If it is not `ok`, or the site
fails while it is `ok`, the maintainer checks the containers on the Arm VM
(**maintainer step**, read-only):

```sh
cd /opt/netweather
docker compose --env-file .env -f docker-compose.yml ps
docker compose --env-file .env -f docker-compose.yml logs --tail=100
```

On the k3s rollback path the maintainer runs
`sudo k3s kubectl -n netweather get pods` on the server instead. Also check
the alerts in [`MONITORING.md`](MONITORING.md).

## Rollout and rollback

**Symptom:** a deploy run failed, or the site is unhealthy after a new
release.

**First command:**

```sh
gh run list --workflow deploy-azure.yml --limit 5
```

**Expected result:** the latest deploy run shows `success`. A successful
deploy prints the exact line `deploy: OK` in the run-command output. To see
that line, read the full log with `gh run view <run-id> --log`.

**Escalation:** read the failed steps with `gh run view <run-id> --log-failed`.
On the current `azure-arm` path,
[`deploy/arm/deploy.sh`](../deploy/arm/deploy.sh) restores the previous
pinned digests by itself when startup or a health check fails, and the run
still fails. If a bad release is still running, the maintainer dispatches
**deploy azure** with the previous released version (**maintainer action**).
On the `azure-k3s` path there is no automatic rollback on `main`; the
maintainer inspects and undoes the rollout on the server (**maintainer
action**; `rollout undo` changes the cluster and is not read-only):

```sh
sudo k3s kubectl -n netweather rollout history deployment/netweather
sudo k3s kubectl -n netweather rollout undo deployment/netweather
sudo k3s kubectl -n netweather rollout status deployment/netweather --timeout=180s
```

Moving production itself back to k3s is described in
[`MIGRATION_ARM.md`](MIGRATION_ARM.md) section 11 and needs the maintainer.
Never use `terraform destroy` to recover: it deletes the Arm VM that runs
production (see [`../deploy/azure/README.md`](../deploy/azure/README.md)).

## Certificate renewal

**Symptom:** a browser TLS warning, a certificate that is close to expiry, or
an uptime failure with a TLS error.

**First command:**

```sh
echo | openssl s_client -connect <public-host>:443 -servername <public-host> 2>/dev/null | openssl x509 -noout -dates -issuer
```

**Expected result:** `notAfter` is in the future and not within the next few
days, and the issuer is the certificate authority used by the Caddy edge,
normally Let's Encrypt.

**Escalation:** check that DNS still points at the edge with
`dig +short <public-host>`. The answer should be the public IP of the main
VM, which the maintainer can confirm. In production the Caddy edge on the main
VM obtains and renews the certificate; its configuration is in the separate
oobir repository. If production is rolled back to k3s, the Caddy edge stays in
front and is pointed back at the k3s Ingress
([`MIGRATION_ARM.md`](MIGRATION_ARM.md) section 11), so the browser still sees
the Caddy certificate. Traefik, which renews with the `letsencrypt` resolver
and stores certificates in `/data/acme.json`
([`../deploy/DOMAINS.md`](../deploy/DOMAINS.md)), serves the public
certificate only if DNS points straight at the k3s server. If the certificate
is expired, close to expiry, or not renewed, tell the maintainer, who checks
the edge logs and confirms that ports 80 and 443 reach the edge. DNS changes
are maintainer actions.

## Disk pressure

**Symptom:** database or write errors in the logs, missing new data, or a
report that a host disk is nearly full. The app's own `disk` self-check
fails below 15% free space ([`DESIGN.md`](DESIGN.md) section 7.5).

**First command (maintainer step, read-only, on the Arm VM):**

```sh
df -h /opt/netweather/data /var/lib/docker
```

**Expected result:** the filesystems that hold `/opt/netweather/data` and
the container images have at least 15% free space, the level below which the
app's `disk` self-check fails.

**Escalation:** a volunteer without host access tells the maintainer. The
maintainer can also check the size of the data directory with
`sudo du -sh /opt/netweather/data` (**maintainer step**, read-only). On the
k3s rollback path the data is on the `netweather-data` claim (1Gi), and the
local-path volume is under `/var/lib/rancher/k3s/storage/` on the node that
mounts it; on that node the maintainer runs
`df -h /var/lib/rancher/k3s/storage` instead. Do not delete the database, its
SQLite write-ahead log (`-wal`) or shared-memory (`-shm`) files, or backups to
free space. Pruning images, resizing a disk, or restoring from a backup are
maintainer actions.

## Failed metrics scrape

**Symptom:** the `NetweatherDown` alert fires, `up{job="netweather"}` is 0
or missing, or `/metrics` rejects the scrape.

**First command:**

```sh
curl -fsS https://<public-host>/healthz
```

**Expected result:** JSON with `"status":"ok"`. If health is `ok`, the app
process answers, and the scrape problem is more likely `NETWEATHER_METRICS`,
the token, or the scrape path.

**Escalation:** `/metrics` on port 2600 needs `NETWEATHER_METRICS=true`
and `Authorization: Bearer` with the UI token. In production, Prometheus in
Compose on the main VM scrapes the Arm VM over the VNet with its own copy of
the token. The maintainer checks `NETWEATHER_METRICS` in
`/opt/netweather/.env` without printing the token, and checks the Prometheus
targets on the main VM (**maintainer steps**). If the token was rotated, both
copies must match; see [Lost or rotated token](#lost-or-rotated-token). The
`deploy/k8s/monitoring` objects apply only to the k3s rollback path. See
[`MONITORING.md`](MONITORING.md).

## Failed uptime check

**Symptom:** a scheduled run of the `uptime` workflow failed, or GitHub
emailed the repository owners about it.

**First command:**

```sh
gh run list --workflow uptime.yml --limit 5
```

**Expected result:** the latest runs show `success`. A failed run logged
`returned HTTP` with a status other than 200, or a `curl` error if the
connection, TLS handshake, or request timed out.

**Escalation:** read the failure with `gh run view <run-id> --log-failed`,
then run the public check yourself:

```sh
curl -sS -o /dev/null -w '%{http_code}\n' https://<public-host>/healthz
```

If it is `200` now, the failure may have been brief, or a delayed scheduled
run. If it is not `200`, follow [First response](#first-response). The
workflow runs every 15 minutes, uses no credentials, and fails on any status
other than 200. GitHub can delay scheduled runs and pauses scheduled workflows
after 60 days without repository activity. See
[`MONITORING.md`](MONITORING.md).

## Lost or rotated token

**Symptom:** UI or API requests fail with 401, the Prometheus scrape fails
with an authentication error, or the UI token is lost or may have leaked.

**First command (maintainer step, read-only, production Compose path):**
check the mode of the env file without printing its contents. This is a
hygiene check; it does not show whether the token is correct or matches the
copy Prometheus uses.

```sh
stat -c '%a %U' /opt/netweather/.env
```

**Expected result:** the mode is `600`.

**Escalation:** a volunteer cannot read or change the token and can only
report the 401 or scrape failure; tell the maintainer. In production the token
is `NETWEATHER_UI_TOKEN` in `/opt/netweather/.env` on the Arm VM, and
Prometheus on the main VM keeps its own copy for the scrape. Creating or
rotating the token, updating both copies, and restarting the containers are
maintainer actions. Rotation signs
out existing sessions. On the k3s rollback path the token is in the Secret
`netweather-auth`; the read and rotation commands are in
[`SECRETS.md`](SECRETS.md). If compromise is suspected, follow section 8 of
[`THREAT_MODEL.md`](THREAT_MODEL.md).

## Related documents

- [`ARCHITECTURE.md`](ARCHITECTURE.md): runtime overview and diagrams
- [`DESIGN.md`](DESIGN.md): application architecture, storage, deployment
- [`IMAGE.md`](IMAGE.md): image build, hardening, supply chain
- [`NETWORKING.md`](NETWORKING.md): container networking and exposure
- [`THREAT_MODEL.md`](THREAT_MODEL.md): risks and the operator runbook in section 8
- [`SECRETS.md`](SECRETS.md): OIDC deploy path, UI token rotation, Terraform state
- [`MONITORING.md`](MONITORING.md): metrics, alerts, uptime check
- [`MIGRATION_ARM.md`](MIGRATION_ARM.md): move from k3s to Arm Compose, rollback to k3s
- [`../deploy/azure/README.md`](../deploy/azure/README.md): Azure hosts, Terraform, bootstrap
- [`../deploy/DOMAINS.md`](../deploy/DOMAINS.md): DNS records and HTTPS
