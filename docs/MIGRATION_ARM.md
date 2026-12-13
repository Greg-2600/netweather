# Move production from k3s to Docker Compose on the Arm VM

Production currently runs as a k3s pod on the Arm VM `netweather-agent-1`
(`Standard_B2pts_v2`, 2 vCPU Arm, about 944 MB usable). The k3s server on the
main VM `netweather` is being removed. This runbook moves the app to Docker
Compose on `netweather-agent-1` and leaves TLS and monitoring on the main VM.

The new shape:

- `netweather-agent-1` runs `netweather` and one client-only `tor` sidecar in
  Docker Compose. It has **no public IP** and uses the private address
  `10.240.1.5`.
- The main VM `netweather` keeps its public address `130.131.120.88`. A Caddy
  edge proxy there (in the **oobir** repo, `deploy/azure-compose`) terminates
  TLS for `netweather.westcountytech.com` and forwards plain HTTP to
  `10.240.1.5:2600` over the private VNet.
- Both VMs share `netweather-vnet` / `netweather-subnet`. The NSG default rule
  `AllowVnetInBound` already allows the proxy-to-app hop, so there is no NSG
  change.
- Prometheus also runs in Compose on the main VM. It scrapes
  `10.240.1.5:2600/metrics` with the bearer token, keeps the job label
  `netweather`, and adds the static label `namespace=netweather` so the
  existing alert expressions still match.

The DNS A record still points at `130.131.120.88`, so it does not change. The
ARM VM stays private; no public address moves to it.

Nothing in this repository creates a VM, moves a public address, or deletes a
host. Removing the k3s server is marked **Approval required from Greg**.

## What production is

The k3s Deployment in `deploy/k8s/deployment.yaml` is one `netweather`
container and one Tor sidecar. Tor listens on `127.0.0.1:9050` in the pod
network namespace. `NETWEATHER_TOR=true` and the exit country list is unset,
so the process rotates exits through that single sidecar.

The database is SQLite, file `/data/netweather.db` on the `netweather-data`
volume. Migrations are SQL files embedded in the binary. They run when the
process opens the database, before it listens. There is no Postgres server and
the binary has no Postgres driver. `deploy/arm/docker-compose.yml` does not
start Postgres. A Postgres container would not fit this host and would not
hold this data.

`NETWEATHER_DAILY_MB` and `NETWEATHER_TOR_DAILY_MB` are not in the Deployment
manifest. The live deployment is the source of truth. On 2026-12-04 Greg set
`NETWEATHER_DAILY_MB=6144` on the cluster. Copy both names from the live
object. Do not leave them blank: a blank value selects the binary default,
which is not what production runs.

TLS and rate limits do not change with the move. The Caddy edge on the main
VM terminates TLS and does not add an edge rate limit, matching the k3s
Ingress and Traefik chart. The process still enforces 60 API requests per
minute with a burst of 20, and 5 login attempts per minute per client with a
process-wide cap of 30 per minute.

The k8s manifests stay in the repository for rollback. Nothing deletes them.

## Memory budget

The live workload was measured on the running pod: `netweather serve` uses
about 376 MB RSS and `tor` about 59 MB, about 440 MB together. The container
limits in `deploy/arm/docker-compose.yml` leave headroom:

| Service | RAM limit | RAM plus swap |
| --- | --- | --- |
| netweather | 640 MB | 1280 MB |
| tor | 128 MB | 256 MB |
| Total | 768 MB | 1536 MB |

640 MB is comfortably above the measured 376 MB and the 256 MiB SQLite map cap
plus the Go heap. 128 MB is about twice the measured Tor RSS. `docs/SCHEMA.md`
estimates about 715 MB for the database file once retention is full; that is
disk, not RSS, and file cache is reclaimable when the container reaches its
limit.

768 MB of container limits plus about 150 MB for Ubuntu and `dockerd` is about
918 MB, inside the 944 MB usable. The real working set is about 440 MB plus
the host, roughly 590 MB. The 150 MB operating-system figure is an estimate;
it was not measured on a `Standard_B2pts_v2`.

The bootstrap script creates a 2048 MB swap file (any size from 1024 through
2048 is accepted) and sets `vm.swappiness=10`, the same swap policy as the k3s
cloud init. Swap is the overflow for a cold start and for map pages, not the
steady state.

It does not fit the six regional Tor sidecars from `compose.yaml` (six times
about 59 MB is already 354 MB before the app). Production does not run those
six. It does not fit a Postgres server either.

If a soak against the real database shows RSS above the 600 MB gate, this host
is too small. The limit and the VM size would both have to rise. Do not
discover that by deleting the k3s hosts first.

## 1. Confirm the target host

The target is the existing Arm VM `netweather-agent-1`. It is already on
`netweather-vnet` / `netweather-subnet` and has no public IP. Confirm the
private address and that no public address is attached:

```sh
az vm show \
  --resource-group netweather-rg \
  --name "$AZURE_ARM_VM_NAME" \
  --show-details \
  --query '{private: privateIps, public: publicIps}' \
  --output json
```

`private` should include `10.240.1.5` and `public` should be empty. The deploy
workflow reads the VM name from the repository variable `AZURE_ARM_VM_NAME`.
Do not set `DEPLOY_TARGET` to `azure-arm` until the checklist below says so.

## 2. Copy the database and env while k3s still runs

Take the backup on the live pod. `VACUUM INTO` is consistent while the process
is running. The release image has no shell and no `tar`, so `kubectl cp`
cannot extract the file. Copy it from the volume directory on the node that
mounts the claim.

```sh
sudo k3s kubectl -n netweather exec deploy/netweather -- \
  /netweather backup -o /data/netweather-migrate.db
sudo k3s kubectl -n netweather get pod -o wide
```

On that node, the local-path volume is under
`/var/lib/rancher/k3s/storage/`. Copy `netweather-migrate.db` out. Do not copy
`netweather.db`, `netweather.db-wal`, or `netweather.db-shm`. A live copy of
those three is a corrupt backup.

Export the live container env before stopping anything. Secret values are
written only to the private file and are not printed. Non-secret names and
values go to the public report.

```sh
sudo ./deploy/arm/export-live-env.sh /tmp/netweather-live.env /tmp/netweather-env-public.txt
```

`export-live-env.sh` reads the same fields with:

```sh
k3s kubectl --kubeconfig /etc/rancher/k3s/k3s.yaml -n netweather \
  get deploy netweather -o jsonpath='{range .spec.template.spec.containers[0].env[*]}{.name}{"\t"}{.value}{"\t"}{.valueFrom.secretKeyRef.name}{"\t"}{.valueFrom.secretKeyRef.key}{"\t"}{.valueFrom.secretKeyRef.optional}{"\t"}{.valueFrom.configMapKeyRef.name}{"\t"}{.valueFrom.configMapKeyRef.key}{"\n"}{end}'
```

and the matching `envFrom` query for every configMapRef and secretRef. Do not
`cat` the private file.

## 3. Stop the k3s agent on the Arm VM

The app pod runs on `netweather-agent-1`, so stopping the agent is the
downtime window. Do this only after sections 2 finished and the backup and env
files are on the host.

```sh
sudo systemctl disable --now k3s-agent
```

Leave the k3s server on the main VM running until the rollback window closes.
The k8s manifests stay usable during that time.

## 4. Bootstrap the host

Run `deploy/arm/bootstrap.sh` as root on `netweather-agent-1`. It installs
Docker Engine and the compose plugin, creates the swap file, creates
`/opt/netweather`, and enables a host firewall that accepts inbound TCP 2600
from the private subnet only. It does not change the Azure network security
group.

```sh
sudo ./deploy/arm/bootstrap.sh
```

`SWAP_SIZE_MB` overrides the swap size (default 2048, values outside 1024 to
2048 are rejected). `NETWEATHER_SUBNET_CIDR` overrides the allowed source
subnet (default `10.240.1.0/24`).

Restore the production database and the private env:

```sh
sudo install -d -m 0700 -o 65532 -g 65532 /opt/netweather/data
sudo install -m 0600 -o 65532 -g 65532 \
  /tmp/netweather-migrate.db /opt/netweather/data/netweather.db
sudo rm -f /opt/netweather/data/netweather.db-wal \
  /opt/netweather/data/netweather.db-shm
sudo install -m 0600 -o root -g root /tmp/netweather-live.env /opt/netweather/.env
rm -f /tmp/netweather-live.env
```

The restored file must be named `netweather.db` and it must not have a WAL
sibling beside it. Confirm the copy is the production file, on the order of
the 715 MB steady-state estimate, not a few kilobytes from an empty start.

## 5. Check the copied env before start

`deploy/arm/.env.example` lists the manifest names, including
`NETWEATHER_DAILY_MB` and `NETWEATHER_TOR_DAILY_MB`, with `COPY_FROM_LIVE`
where the manifest has no value. The file from section 2 replaces that
example. Do not type a budget by hand.

Append the image pins. They are not part of the live container env. A
placeholder digest is not a rollback target.

```sh
sudo sh -c 'printf "%s\n" \
  "NETWEATHER_IMAGE=ghcr.io/greg-2600/netweather@sha256:<digest>" \
  "NETWEATHER_TOR_IMAGE=ghcr.io/greg-2600/netweather-tor@sha256:<digest>" \
  >> /opt/netweather/.env'
sudo chmod 600 /opt/netweather/.env
```

Compare names and non-secret values against the public report. The script
prints a non-secret mismatch. A secret mismatch names the variable and does
not print the value. Stop if this command exits non-zero. `NETWEATHER_DAILY_MB`
on the host must be the live value (for example `NETWEATHER_DAILY_MB=6144` on
2026-12-04, unless the live object has changed since).

```sh
sudo /opt/netweather/compare-live-env.sh /tmp/netweather-env-public.txt /opt/netweather/.env
```

## 6. Start on the private address

With the app pod stopped, start the stack:

```sh
cd /opt/netweather
docker compose --env-file .env -f docker-compose.yml pull
docker compose --env-file .env -f docker-compose.yml up -d
curl -fsS http://127.0.0.1:2600/healthz
```

`/healthz` should report `"status":"ok"` and the version you pinned. Port 2600
is published on `127.0.0.1` and on `10.240.1.5` only, never `0.0.0.0`.

Measure RSS against this database, not against a fresh file. The container has
no shell, so read `/proc/<pid>/status` on the host. `deploy/arm/measure-rss.sh`
exits non-zero when the file is under 50 MB (that is not the production copy)
or when `VmRSS` is over the 600 MB gate. Override the gate with
`RSS_LIMIT_MB`. Do not point the edge at this host when it fails.

```sh
cd /opt/netweather
cid="$(docker compose --env-file .env -f docker-compose.yml ps -q netweather)"
pid="$(docker inspect -f '{{.State.Pid}}' "$cid")"
sudo /opt/netweather/measure-rss.sh "$pid" /opt/netweather/data/netweather.db
```

## 7. Point the Caddy edge at the Arm VM

TLS terminates on the main VM `netweather`, in the **oobir** repository under
`deploy/azure-compose`. That stack owns the Caddy site for
`netweather.westcountytech.com`. Change its upstream from the old k3s
Ingress to the private ARM address:

```caddyfile
netweather.westcountytech.com {
    encode gzip
    reverse_proxy 10.240.1.5:2600
}
```

Reload or redeploy that stack in the oobir repo. It reaches the app over the
VNet. The ARM VM has no public IP, and no NSG change is needed because
`AllowVnetInBound` already allows the hop.

Confirm the public path through the edge:

```sh
curl -fsS https://netweather.westcountytech.com/healthz
```

It should report `"status":"ok"` and the same version as the local check.

## 8. Move monitoring to Compose on the main VM

Prometheus now runs in Compose on the main VM. It scrapes the Arm VM over the
VNet with the bearer token and keeps the labels the alert rules already use:

- target `10.240.1.5:2600`, path `/metrics`, bearer token from the same
  secret the app uses;
- `job: netweather`;
- static label `namespace=netweather`.

That static label is what lets the existing dashboard and alert expressions
such as `netweather_targets{job="netweather"}` keep matching without edits.

Kubernetes provided the `up` and `kube_deployment_status_replicas_available`
series through kube-state-metrics. With no cluster, the
`NetweatherHealthzFailing` alert is replaced by a blackbox exporter probe of
`https://netweather.westcountytech.com/healthz` (or the private
`http://10.240.1.5:2600/healthz`). Keep the same alert name, `for`, severity,
and annotations so routing is unchanged. `NetweatherDown` still watches `up`
for the `netweather` job, and `NetweatherIncidentsOpenRising` is unaffected.

The ServiceMonitor and PrometheusRule under `deploy/k8s/monitoring` stay in the
repository with the rest of the manifests for rollback. They are not applied
after cutover.

## 9. Turn on the arm deploy path

Set repository variables (not secrets) in the `azure-production` environment:

- `AZURE_ARM_VM_NAME`: `netweather-agent-1`.
- `DEPLOY_TARGET`: `azure-arm`.

Leave `AZURE_CLIENT_ID`, `AZURE_TENANT_ID`, and `AZURE_SUBSCRIPTION_ID` as
they are. The job still signs in with the existing `netweather-gha` identity
and still waits on the `azure-production` environment gate.

Set `DEPLOY_TARGET` only after the public `/healthz` in section 7 succeeded.
The arm path pulls the manifest-list digest for the app and for
`netweather-tor`, writes those digests into `/opt/netweather/.env`, runs
`docker compose pull` and `docker compose up -d`, and waits until both
`http://127.0.0.1:2600/healthz` and
`https://netweather.westcountytech.com/healthz` report the release version.
Opening the database is the migration; there is no separate migrate command.
On failure it starts the previous digests and does not print `deploy: OK`.
After a success it deletes image IDs older than the newest three for each
repository. It never reads or prints the rest of `.env` and never rewrites
`./data`.

Unset `DEPLOY_TARGET`, or set it back to `azure-k3s`, to return later deploys
to the k3s VM during the rollback window.

## 10. Verification

- `https://netweather.westcountytech.com/healthz` returns `"status":"ok"` and
  the expected `"version"` through the main-VM edge.
- `dig +short netweather.westcountytech.com` is still `130.131.120.88` (the
  main VM), unchanged.
- `docker compose ps` on `netweather-agent-1` shows only `netweather` and
  `tor` running. There is no Caddy container on this host.
- Section 5 compared env names and non-secret values with the live deployment,
  and `NETWEATHER_DAILY_MB` matched the live value.
- Section 6 measured `VmRSS` on the restored production database and it was
  within the 600 MB gate.
- `docker stats --no-stream` shows each container under its RAM limit.
- `free -h` still shows the swap file, and `swapon --show` lists `/swapfile`.
- `ufw status` allows 2600/tcp from `10.240.1.0/24` and does not allow 22.
- Tor's log shows a client circuit. It must not show a relay descriptor.
- `/metrics` on port 2600 requires the bearer token. Prometheus in Compose on
  the main VM scrapes it with `job="netweather"` and `namespace="netweather"`.
- The k3s server on the main VM is still running until the rollback window
  closes.

## 11. Roll back to k3s

The k8s manifests and the k3s server are kept for this window.

1. Point the Caddy edge back at the k3s Ingress in the oobir repo and reload.
2. Set `DEPLOY_TARGET` back to `azure-k3s` (or delete the variable) and, if
   needed, re-enable the agent with `sudo systemctl enable --now k3s-agent`.
3. The k3s database is the copy from before cutover. Probes stored on the Arm
   host after the move are not on that copy. Do not copy the Arm database onto
   the k3s pod if the Arm process has applied a newer schema. The older binary
   refuses to open it.
4. Dispatch the deploy workflow if you want the k3s path to set the image tags
   again. The `azure-production` gate still applies.

## 12. Delete the k3s server

**Approval required from Greg.** Do not delete it because the Arm host answered
`/healthz` once. Delete only after Greg decides the rollback window is closed.
Deleting it throws away the pre-cutover database on the server volume.

The server VM is `netweather`. Keep `netweather-public-ip`: the main VM and
the Caddy edge use it.

```sh
az vm delete --resource-group netweather-rg --name netweather --yes
```
