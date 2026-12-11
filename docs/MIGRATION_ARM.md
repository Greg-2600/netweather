# Move production from k3s to one Arm VM

This runbook is the cutover from the k3s cluster to one Azure VM,
`Standard_B2pts_v2` (2 vCPU Arm, about 1 GiB of RAM, about 944 MB usable),
running Docker Compose. DNS stays on `netweather.westcountytech.com`. The
address `130.131.120.88` moves from the k3s server NIC to the Arm NIC, so the
A record does not change.

Nothing in this repository creates the VM, moves the address, or deletes the
k3s hosts. Two steps below are marked **Approval required from Greg** and are
not part of the deploy workflow: moving `130.131.120.88`, and deleting the
k3s VMs.

The deploy workflow keeps the `azure-production` approval gate. Until the
repository variable `DEPLOY_TARGET` is `azure-arm`, a release still updates
the k3s VM named `netweather` in `netweather-rg`.

## What production is

The k3s Deployment in `deploy/k8s/deployment.yaml` is one `netweather`
container and one Tor sidecar. Tor listens on `127.0.0.1:9050` in the pod
network namespace. `NETWEATHER_TOR=true` and the exit country list is unset,
so the process rotates exits through that single sidecar.

The database is SQLite, file `/data/netweather.db` on the `netweather-data`
volume. Migrations are SQL files embedded in the binary. They run when the
process opens the database, before it listens. There is no Postgres server
and the binary has no Postgres driver. `deploy/arm/docker-compose.yml` does
not start Postgres. A Postgres container would not fit this host (see the
memory budget) and would not hold this data.

Traefik terminates TLS for `netweather.westcountytech.com`. The Ingress and
the Traefik chart do not set an edge rate limit. The process still enforces
60 API requests per minute with a burst of 20, and 5 login attempts per
minute per client with a process wide cap of 30 per minute. The Caddyfile
does not add a second limit.

`NETWEATHER_DAILY_MB` and `NETWEATHER_TOR_DAILY_MB` are not in the
Deployment manifest. The live deployment is the source of truth. On
2026-12-04 Greg set `NETWEATHER_DAILY_MB=6144` on the cluster. Copy both
names from the live object. Do not leave them blank: a blank value selects
the binary default, which is not what production runs.

## Memory budget

Measured on a build of this repository (cold database, not the production
file). RSS is from `/proc/<pid>/status`. Section 5 repeats the measurement
on the Arm VM against the restored production database before the public IP
moves. That later number is the cutover gate. The table below is only the
cold start.

| Process | What was measured | VmRSS | Anonymous |
| --- | --- | --- | --- |
| netweather | 1002 target fleet, metrics on, Tor rotation configured, about 60 seconds of probing. Database file 688 KB, WAL about 4 MB. | 35 MB | 16 MB |
| tor | Tor 0.4.9.11, client only, a few seconds after start | 64 MB | 52 MB |
| caddy | Caddy 2.10.2 serving one site | 43 MB | 10 MB |

The release binary was 22 MB. SQLite is capped in `internal/store/store.go`
at a 16 MiB page cache (`cache_size(-16000)`) and a 256 MiB memory map
(`mmap_size(268435456)`). `docs/SCHEMA.md` estimates about 715 MB for the
database file once retention is full. That figure is disk, not RSS. File
cache is reclaimable when the container hits its memory limit. The map cap
stops the process from pinning the whole file.

Container limits in `deploy/arm/docker-compose.yml`:

| Service | RAM limit | RAM plus swap |
| --- | --- | --- |
| netweather | 384 MB | 768 MB |
| tor | 128 MB | 256 MB |
| caddy | 64 MB | 128 MB |
| Total | 576 MB | 1152 MB |

384 MB is about eleven times the measured cold RSS and sits above the 256 MiB
map cap plus that cold heap, so growth of the page cache and the Go heap has
room before the kernel reclaims cache. 128 MB is about twice the measured Tor
RSS and below the 256 MiB Kubernetes limit, which cannot be reserved beside
the app on this host. 64 MB covers the measured Caddy RSS.

576 MB of container limits plus about 250 MB for Ubuntu and `dockerd` is
about 826 MB. That fits in the roughly 850 MB envelope and in the 944 MB the
size leaves usable. The 250 MB operating system figure is an estimate. It was
not measured on a `Standard_B2pts_v2`.

The bootstrap script creates a 2048 MB swap file (any size from 1024 through
2048 is accepted) and sets `vm.swappiness=10`, the same swap policy as the
k3s cloud init. Swap is the overflow for a cold start and for map pages, not
the steady state. The measured working set fits in RAM.

It fits one app, one Tor process, and Caddy. It does not fit the six regional
Tor sidecars from `compose.yaml` (six times the measured 64 MB is already
384 MB before the app). Production does not run those six. It does not fit a
Postgres server either. A small server at `shared_buffers=32MB` is still on
the order of 70 to 120 MB, which would push the total past 944 MB once the
operating system is counted, and the application would keep using SQLite.

If a soak against the real database shows anonymous RSS above the 384 MB
limit, this host is too small. The limit and the VM size would both have to
rise. Do not discover that by deleting the k3s VMs first.

## 1. Create the Arm VM

Do this yourself. This repository does not apply it.

Create an Ubuntu 24.04 Arm64 VM, size `Standard_B2pts_v2`, in
`netweather-rg`, on `netweather-vnet` / `netweather-subnet`, attached to the
existing `netweather-nsg`. Do not attach `netweather-public-ip`. That address
stays on `netweather-server-nic` until the approval step below.

```sh
az vm create \
  --resource-group netweather-rg \
  --name "$AZURE_ARM_VM_NAME" \
  --image Canonical:ubuntu-24_04-lts:server-arm64:latest \
  --size Standard_B2pts_v2 \
  --admin-username azureuser \
  --ssh-key-values ~/.ssh/id_ed25519.pub \
  --public-ip-address "" \
  --nsg netweather-nsg \
  --vnet-name netweather-vnet \
  --subnet netweather-subnet
```

Confirm the production address is still on the k3s server and the new VM has
no public address:

```sh
az network public-ip show \
  --resource-group netweather-rg \
  --name netweather-public-ip \
  --query ipAddress \
  --output tsv
az vm list-ip-addresses \
  --resource-group netweather-rg \
  --name "$AZURE_ARM_VM_NAME" \
  --output table
```

The public IP query should print `130.131.120.88`. Record the new NIC name
and the private IP. The deploy workflow reads the VM name from the repository
variable `AZURE_ARM_VM_NAME`. Set that variable when the VM exists. Leave
`DEPLOY_TARGET` unset, or set it to `azure-k3s`, until the checklist says
otherwise.

## 2. Copy the database while SSH still works

Do this before bootstrap. Bootstrap's last step allows inbound TCP 80 and
443 only, which closes SSH from the k3s server.

Take the backup on the live pod. `VACUUM INTO` is consistent while the
process is running. The release image has no shell and no `tar`, so
`kubectl cp` cannot extract the file. Copy it from the volume directory on
the node that mounts the claim.

```sh
sudo k3s kubectl -n netweather exec deploy/netweather -- \
  /netweather backup -o /data/netweather-migrate.db
sudo k3s kubectl -n netweather get pod -o wide
```

On that node, the local-path volume is under
`/var/lib/rancher/k3s/storage/`. Copy `netweather-migrate.db` out. Do not
copy `netweather.db`, `netweather.db-wal`, or `netweather.db-shm`. A live
copy of those three is a corrupt backup.

Copy `deploy/arm` and the backup to the Arm host over the private IP. Then:

```sh
sudo install -d -m 0700 -o 65532 -g 65532 /opt/netweather/data
sudo install -m 0600 -o 65532 -g 65532 \
  /tmp/netweather-migrate.db /opt/netweather/data/netweather.db
sudo rm -f /opt/netweather/data/netweather.db-wal \
  /opt/netweather/data/netweather.db-shm
```

The restored file must be named `netweather.db` and it must not have a WAL
sibling beside it. Confirm the copy is the production file, on the order of
the 715 MB steady state estimate, not a few kilobytes from an empty start.

While SSH to the Arm host still works, export the live container env on the
k3s server and copy the files across. The export runs:

```sh
k3s kubectl --kubeconfig /etc/rancher/k3s/k3s.yaml -n netweather \
  get deploy netweather -o jsonpath='{range .spec.template.spec.containers[0].env[*]}{.name}{"\t"}{.value}{"\t"}{.valueFrom.secretKeyRef.name}{"\t"}{.valueFrom.secretKeyRef.key}{"\t"}{.valueFrom.secretKeyRef.optional}{"\t"}{.valueFrom.configMapKeyRef.name}{"\t"}{.valueFrom.configMapKeyRef.key}{"\n"}{end}'
```

and the same `k3s kubectl --kubeconfig /etc/rancher/k3s/k3s.yaml -n netweather get deploy netweather -o jsonpath` for `envFrom`, including every configMapRef and secretRef. `deploy/arm/export-live-env.sh` is that pair of queries. Secret values are written only into the private file. They are not printed. Non-secret names and values are written to the public report.

From a checkout of this repository on the k3s server:

```sh
sudo ./deploy/arm/export-live-env.sh /tmp/netweather-live.env /tmp/netweather-env-public.txt
scp /tmp/netweather-live.env azureuser@"$ARM_PRIVATE_IP":/tmp/netweather-live.env
scp /tmp/netweather-env-public.txt azureuser@"$ARM_PRIVATE_IP":/tmp/netweather-env-public.txt
rm -f /tmp/netweather-live.env
```

Do not `cat` the private file. On the Arm host:

```sh
sudo install -m 0600 -o root -g root /tmp/netweather-live.env /opt/netweather/.env
rm -f /tmp/netweather-live.env
```

## 3. Bootstrap the host

Run `deploy/arm/bootstrap.sh` as root. It installs Docker Engine and the
compose plugin, creates the swap file, creates `/opt/netweather`, and
enables a host firewall that allows inbound TCP 80 and 443 only. It does
not change the Azure network security group, and it does not move the
public IP.

```sh
sudo ./bootstrap.sh
```

`SWAP_SIZE_MB` overrides the size. The default is 2048. Values outside 1024
to 2048 are rejected.

The firewall closes inbound SSH at the end of the script. Azure
`run-command` does not use SSH and still works.

## 4. Check the copied env before start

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
on the host must be the live value (6144 on 2026-12-04, unless the live
object has changed since).

```sh
sudo /opt/netweather/compare-live-env.sh /tmp/netweather-env-public.txt /opt/netweather/.env
```

## 5. Start on the private address

With the public IP still on the k3s server, start the stack from a
run-command on the Arm VM:

```sh
cd /opt/netweather
docker compose --env-file .env -f docker-compose.yml pull
docker compose --env-file .env -f docker-compose.yml up -d
curl -fsS http://127.0.0.1:2600/healthz
```

`/healthz` should report `"status":"ok"` and the version you pinned. Caddy
will not have a publicly trusted certificate yet, because Let's Encrypt
still reaches the k3s host. That is expected. Leave the k3s VMs running.

Measure RSS against this database, not against a fresh file. The container
has no shell, so read `/proc/<pid>/status` on the host.
`deploy/arm/measure-rss.sh` exits non-zero when the file is under 50 MB
(that is not the production copy) or when `VmRSS` is over the 384 MB limit.
Do not continue to the IP move when it fails. Record the printed file size
next to the 715 MB steady state estimate.

```sh
cd /opt/netweather
cid="$(docker compose --env-file .env -f docker-compose.yml ps -q netweather)"
pid="$(docker inspect -f '{{.State.Pid}}' "$cid")"
sudo /opt/netweather/measure-rss.sh "$pid" /opt/netweather/data/netweather.db
```

## 6. Move the public IP

**Approval required from Greg.** Do not run this section unless Greg has
approved the move. The workflow does not run it. DNS is unchanged only
because this address is the one the A record already uses.

Confirm the address, then detach it from the k3s server NIC and attach it
to the Arm NIC recorded in section 1. `internal` is the ip-config name
Terraform uses on the server NIC.

```sh
az network public-ip show \
  --resource-group netweather-rg \
  --name netweather-public-ip \
  --query ipAddress \
  --output tsv

az network nic ip-config update \
  --resource-group netweather-rg \
  --nic-name netweather-server-nic \
  --name internal \
  --remove publicIPAddress

az network nic ip-config update \
  --resource-group netweather-rg \
  --nic-name "$ARM_NIC_NAME" \
  --name internal \
  --public-ip-address netweather-public-ip
```

Stop if the show command prints anything other than `130.131.120.88`.

After the address answers on the Arm VM, restart Caddy so it can finish the
HTTP challenge:

```sh
cd /opt/netweather
docker compose --env-file .env -f docker-compose.yml restart caddy
curl -fsS https://netweather.westcountytech.com/healthz
```

## 7. Turn on the arm deploy path

Repository variables, not secrets:

- `AZURE_ARM_VM_NAME`: the VM name from section 1.
- `DEPLOY_TARGET`: `azure-arm`.

Leave `AZURE_CLIENT_ID`, `AZURE_TENANT_ID`, and `AZURE_SUBSCRIPTION_ID` as
they are. The job still signs in with the existing `netweather-gha`
identity and still waits on the `azure-production` environment.

Set `DEPLOY_TARGET` only after the public `/healthz` in section 6 succeeded.
The arm path pulls the manifest list digest for the app and for
`netweather-tor`, writes those digests into `.env`, runs `docker compose up
-d`, and waits until `http://127.0.0.1:2600/healthz` and
`https://netweather.westcountytech.com/healthz` both report the release
version. Opening the database is the migration. There is no separate migrate
command. On failure it restores `netweather.db.pre-migration-v*.db` from
this attempt when one exists (an older binary refuses a newer schema),
starts the previous digests, and does not print `deploy: OK`. After a
success it deletes image IDs older than the newest three for each
repository.

Unset `DEPLOY_TARGET`, or set it back to `azure-k3s`, to return later
deploys to the k3s VM. That does not move the IP back.

## 8. Verification

- `https://netweather.westcountytech.com/healthz` returns `"status":"ok"` and
  the expected `"version"`.
- `dig +short netweather.westcountytech.com` is still `130.131.120.88`.
- `docker compose ps` shows `netweather`, `tor`, and `caddy` running.
- Section 4 compared env names and non-secret values with the live
  deployment, and `NETWEATHER_DAILY_MB` matched the live value.
- Section 5 measured `VmRSS` on the restored production database and it was
  within 384 MB.
- `docker stats --no-stream` shows each container under its RAM limit.
- `free -h` still shows the swap file, and `swapon --show` lists `/swapfile`.
- `ufw status` allows 80/tcp and 443/tcp and does not allow 22.
- Tor's log shows a client circuit. It must not show a relay descriptor.
- `/metrics` on port 2600 requires the bearer token. The public proxy does
  not need a separate Prometheus container. The k3s monitoring manifests
  were never applied by cloud init.
- The k3s VMs are still running.

## 9. Roll back to k3s

1. Set `DEPLOY_TARGET` to `azure-k3s`, or delete the variable.
2. **Approval required from Greg** to move `130.131.120.88` back. Reverse
   section 6: remove the address from the Arm NIC and attach
   `netweather-public-ip` to `netweather-server-nic` ip-config `internal`.
3. The k3s database is the copy from before cutover. Probes stored on the
   Arm host after the move are not on that copy. Do not copy the Arm
   database onto the k3s pod if the Arm process has applied a newer schema.
   The older binary refuses to open it.
4. Dispatch the deploy workflow if you want the k3s path to set the image
   tags again. The `azure-production` gate still applies.

## 10. Delete the k3s VMs

**Approval required from Greg.** Do not run this because the Arm host
answered `/healthz` once. Delete only after Greg decides the k3s hosts are
finished. Deleting them throws away the pre-cutover database on the volume.

The server VM is `netweather`. The agent, when `agent_count` is 1, is
`netweather-agent-1`. Do not delete `netweather-public-ip`. The Arm NIC is
using it.

```sh
az vm delete --resource-group netweather-rg --name netweather --yes
az vm delete --resource-group netweather-rg --name netweather-agent-1 --yes
```
