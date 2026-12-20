# Deploy netweather on Azure

Production now runs netweather and Tor in Docker Compose on the Arm VM
`netweather-agent-1` (`Standard_B2pts_v2`, private `10.240.1.5`, **no public
IP**). TLS is not terminated on that host. A Caddy edge proxy on the main VM
`netweather` terminates TLS for `netweather.westcountytech.com` and forwards
plain HTTP to `10.240.1.5:2600` over `netweather-vnet` / `netweather-subnet`;
the NSG default `AllowVnetInBound` rule already allows that hop, so no NSG
change is needed. Prometheus also runs in Compose on the main VM and scrapes
`10.240.1.5:2600/metrics` with the bearer token, keeping `job="netweather"`
and adding `namespace="netweather"` so the existing alerts keep matching.
The Caddy and Prometheus compose stacks live in the **oobir** repo under
`deploy/azure-compose`.

After cutover the deploy workflow targets the Arm host:

- `DEPLOY_TARGET=azure-arm`
- `AZURE_ARM_VM_NAME=netweather-agent-1`

The k3s manifests in `deploy/k8s` stay in this repository for rollback. The
k3s material below remains the rollback path and the historical design.

The rest of this directory contains a small Terraform module and Kubernetes
manifests for a two node k3s deployment. Terraform creates a resource group, a
virtual network, a subnet, a network security group, one public IP address, one
k3s server VM, and one k3s agent VM for each value of `agent_count` (one by
default). The first VM is the k3s server and the second VM is a k3s agent. Cloud init
installs k3s on both nodes and the server applies the manifests. There is no
Azure Kubernetes Service control plane and no managed Kubernetes service.

The module creates cloud resources. Read the plan before you apply it, and run
the teardown steps when you are done.

## Two node design

The default server size is Standard_B2ats_v2, an AMD size with 2 vCPUs and
1 GiB of RAM. The default agent size is Standard_B2pts_v2, an Arm size with
2 vCPUs and 1 GiB of RAM. Azure for Students covers 750 free hours for each of
these sizes, so running one server and one agent stays inside the free compute
allowance when the VMs share the month. The server is the only node with a
public IP address. The agent has no public IP address and joins the cluster over
the private subnet by connecting to the server at `https://10.240.1.4:6443`.

Terraform uses `10.240.0.0/16` for the virtual network and `10.240.1.0/24` for
the subnet. The node network must not overlap the k3s pod network
(`10.42.0.0/16`) or the k3s service network (`10.43.0.0/16`). If those ranges
overlap, the pod route on an agent can capture traffic for the server address,
and the agent will lose its connection to the API server. Keep `vnet_cidr`,
`subnet_cidr`, `k3s_cluster_cidr`, and `k3s_service_cidr` on separate ranges.

Both nodes use a 64 GiB Premium SSD, which is the P6 disk size. The P6 Premium
SSD allowance is included in the free disk allowance, so the disks are not a
paid item at this size. The default storage account type is Premium_LRS. Set
`os_disk_storage_account_type` to StandardSSD_LRS or Standard_LRS if your
subscription does not offer the Premium SSD allowance.

The only expected paid item is the Standard static IPv4 public IP address, at
about 3.60 USD per month. The module creates no NAT gateway, no load balancer,
and no other billable network resource. The subnet uses default outbound access
so the agent, which has no public IP, can still reach the internet to download
k3s and the container image.

## Cost note

This design should fit inside the 100 USD Azure for Students credit for 12
months under these assumptions:

- The Standard_B2ats_v2 server and the Standard_B2pts_v2 agent are covered by
  the student free compute allowance of 750 hours per size.
- Both root disks use the 64 GiB P6 Premium SSD size, which is covered by the
  free disk allowance.
- There is one Standard static public IP address at about 3.60 USD per month.
- There are no extra disks, snapshots, NAT gateways, load balancers, or large
  outbound transfers.

Check the Azure pricing page for your region before you apply. The auto shutdown
option stops the VMs on a daily schedule, which can stretch the credit further.
A stopped VM keeps its disks, and the static public IP stays allocated, so those
charges continue while the VMs are stopped.

## Memory note

This note describes the k3s rollback path. The memory budget for the production
Compose deployment is in `docs/MIGRATION_ARM.md`.

Each node has only 1 GiB of RAM. The default install runs the full 1002 target
fleet plus one Tor sidecar, which is tight on 1 GiB even with the 2 GB swap file
that cloud init creates at `/swapfile`. Both cloud init templates create the
swap file and set `vm.swappiness=10` before installing k3s. Expect some swapping
during a soak. If you need more headroom, raise `server_vm_size` or
`agent_vm_size`, or add agents with `agent_count`. The Terraform defaults stay on
the free student sizes for cost. The app pod is pinned to the agent node with a
node selector, so the server only runs the k3s control plane and Traefik. Keep
`app_node_arch` set to `arm64` to match the default Arm agent, or set it to an
empty string to leave the pod free to schedule on any node.

## Files

- `deploy/azure/terraform`: provider, resource group, virtual network, subnet,
  network security group, public IP address, k3s server and agent VMs, optional
  auto shutdown, outputs, and the server and agent cloud init templates.
- `deploy/k8s`: namespace, PersistentVolumeClaim, Deployment, Service, the
  Traefik Ingress, and the HelmChartConfig that enables the Let's Encrypt ACME
  resolver.
- `deploy/k8s/monitoring`: Prometheus Operator ServiceMonitor and PrometheusRule
  for `/metrics` and alerts. Cloud init never applies this directory.
- `deploy/DOMAINS.md`: DNS pattern for one A record per app under
  `westcountytech.com`.
- `.github/workflows/azure_k3s.yml`: CI checks only. It runs Terraform format
  checks, `terraform init -backend=false`, `terraform validate`, kubeconform,
  and the monitoring checks (kubeconform against the Operator CRD schemas, plus
  promtool rule checks and tests). It never runs apply and uses no Azure
  credentials.
- `.github/workflows/deploy-azure.yml`, `scripts/deploy_azure_k3s.sh`, and
  `deploy/arm/deploy.sh`: the deploy workflow and its remote scripts. Rollback
  behavior, the k3s `--dry-run` and manual verification steps, and the
  maintainer approval step are documented in
  [`docs/SECRETS.md`](../../docs/SECRETS.md#rollback).
- `.github/workflows/uptime.yml`: scheduled public `/healthz` check every 15
  minutes with no credentials.
- `deploy/arm` and `docs/MIGRATION_ARM.md`: the production Docker Compose
  path on the existing 1 GiB Arm VM `netweather-agent-1`. It runs netweather
  plus Tor with no public IP; the main-VM Caddy edge terminates TLS. The
  `deploy/arm` files do not create that VM. The k3s deploy is the rollback path
  until the k3s server is deleted. The Terraform module in this directory did
  create `netweather-agent-1` as the default agent VM.
- `deploy/azure/REVIEW.md`: the review of the Terraform module for issue #10.
- `.github/workflows/lint.yml`: runs `tflint` and `trivy config` on the
  Terraform module, in addition to the checks in `azure_k3s.yml`.

The raw manifests in `deploy/k8s` are canonical and are what cloud init applies.
The Helm chart in `deploy/helm/netweather` is a reference renderer of the same
objects and is not used by cloud init or applied in production.

## Kubernetes probes

The app serves `/healthz` without authentication on the named container port
`http` (2600). The Deployment uses three HTTP probes:

- `startupProbe`: runs every 5 seconds with a failure threshold of 30, so a slow
  first start may take up to 150 seconds before the pod is restarted. The other
  two probes wait until it succeeds.
- `readinessProbe`: starts after 5 seconds and runs every 10 seconds with a
  3 second timeout and 3 failures. A failing pod is taken out of the Service
  endpoints, so it gets no traffic, but it is not restarted.
- `livenessProbe`: starts after 15 seconds and runs every 20 seconds with a
  3 second timeout and 3 failures. A pod that stops answering is restarted.

## Prerequisites

- Terraform 1.5 or newer.
- An Azure for Students subscription. Signing in to Azure and running
  `terraform apply` are maintainer steps. Greg signs in with the Azure CLI
  himself, using `az login`, before he runs Terraform. Contributors can review
  and check the module without Azure credentials.
- An SSH key pair. The module takes the public key. Keep the private key on your
  machine and out of this repository.
- GHCR images built from this repository. The release workflow publishes the
  netweather and netweather-tor images. The netweather image is multi arch, so
  the same tag runs on both the x86_64 server and the Arm agent. The manifests
  have placeholder image names, and cloud init replaces them with the
  `netweather_image` value and a Tor image that uses the same tag.
- kubectl if you want to inspect the cluster from your machine.

## Deploy

1. Sign in with the Azure CLI. This step is yours to run.

   ```sh
   az login
   az account show
   ```

2. Enter the Terraform directory.

   ```sh
   cd deploy/azure/terraform
   ```

3. Copy the tracked template to a local `terraform.tfvars`, which git ignores,
   and replace the key and CIDR values with your own.

   ```sh
   cp terraform.tfvars.example terraform.tfvars
   ```

   ```hcl
   ssh_public_key   = "ssh-ed25519 AAAA... your-key-comment"
   ssh_allowed_cidr = "203.0.113.10/32"

   # Optional overrides.
   # location              = "northcentralus"
   # resource_group_name   = "netweather-rg"
   # server_vm_size        = "Standard_B2ats_v2"
   # agent_vm_size         = "Standard_B2pts_v2"
   # agent_count           = 1
   # app_allowed_cidr      = "203.0.113.0/24"
   # vnet_cidr             = "10.240.0.0/16"
   # subnet_cidr           = "10.240.1.0/24"
   # server_private_ip     = "10.240.1.4"
   # k3s_cluster_cidr      = "10.42.0.0/16"
   # k3s_service_cidr      = "10.43.0.0/16"
   # public_ip_sku         = "Standard"
   # root_disk_size_gb     = 64
   # swap_size_mb          = 2048
   # auto_shutdown_enabled = true
   # auto_shutdown_time    = "1900"
   # netweather_image      = "ghcr.io/greg-2600/netweather:1.0.1"
   # ingress_host          = "netweather.westcountytech.com"
   # acme_email            = "greg@westcountytech.com"
   ```

   If Azure rejects a Basic public IP for your subscription or region, keep
   `public_ip_sku` set to `Standard`. The Standard SKU is the default.

4. Initialize, check, and apply.

   ```sh
   terraform init
   terraform fmt -check
   terraform validate
   terraform plan -out netweather.tfplan
   terraform apply netweather.tfplan
   ```

5. Read the outputs. Cloud init needs a few minutes to install k3s and pull the
   image. The public IP is the target for the DNS records described in
   `deploy/DOMAINS.md`. The agent private IPs are listed in
   `agent_private_ips`.

   ```sh
   terraform output
   terraform output -raw public_ip
   terraform output -raw app_url
   terraform output -raw public_ip_url
   terraform output -json agent_private_ips
   ```

6. Check the cluster over SSH. Only the server has a public IP. Use it as a jump
   host if you want to reach an agent.

   ```sh
   ssh -i /path/to/private_key azureuser@"$(terraform output -raw public_ip)"
   sudo k3s kubectl get nodes -o wide
   sudo k3s kubectl -n netweather get pods
   sudo k3s kubectl -n netweather get ingress
   ```

7. Create the DNS records from `deploy/DOMAINS.md` if they do not exist, then
   open the `app_url` value in a browser. The network security group allows
   ports 80 and 443. It keeps SSH on port 22 and does not open port 6443 to the
   internet. Traffic inside the virtual network is allowed by the default
   AllowVnetInBound rule, so the agent can reach the server API on 6443. The
   deployment creates a random UI token in a Kubernetes Secret. Read it with
   this command on the server.

   ```sh
   sudo k3s kubectl -n netweather get secret netweather-auth \
     -o jsonpath='{.data.token}' | base64 -d
   ```

To apply the manifests by hand, use a local cluster context and these commands.
Replace both image placeholders with your GHCR images.

```sh
kubectl apply -f deploy/k8s/traefik-config.yaml
kubectl apply -f deploy/k8s/namespace.yaml
kubectl -n netweather create secret generic netweather-auth \
  --from-literal=token="$(openssl rand -hex 24)" \
  --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f deploy/k8s/pvc.yaml
sed -e 's|ghcr.io/OWNER/netweather:latest|ghcr.io/your-user/netweather:latest|' \
  -e 's|ghcr.io/OWNER/netweather-tor:latest|ghcr.io/your-user/netweather-tor:latest|' \
  deploy/k8s/deployment.yaml | kubectl apply -f -
kubectl apply -f deploy/k8s/service.yaml
kubectl apply -f deploy/k8s/ingress.yaml
```

The Ingress defaults to `netweather.westcountytech.com`. Change the `host`
and `tls` entries in `deploy/k8s/ingress.yaml` to use a different name.

To skip the Ingress, do not apply `deploy/k8s/ingress.yaml`. Use port forwarding
instead.

```sh
kubectl -n netweather port-forward svc/netweather 2600:80
```

## Review outcome

I reviewed every file in `deploy/azure/terraform` for issue #10. The findings
are in [`REVIEW.md`](REVIEW.md). The review changed only variable validations,
description text, and documentation. It did not rename a resource, change a
default, or change anything that replaces a VM, and nothing was applied to
Azure.

- The new validations reject malformed values, such as a CIDR without a prefix
  length, a port outside 1 to 65535, or a private key passed as
  `ssh_public_key`. They accept every default and the example values file.
- `ssh_allowed_cidr` is still required. `app_allowed_cidr` still defaults to
  `*`, which keeps ports 80 and 443 open to every source for the public site.
- Terraform state holds the k3s join token and the cloud init data that contains
  it. Never commit state, plan files, or a real `terraform.tfvars`. See
  [`REVIEW.md`](REVIEW.md#state-handling).
- Items that could change live resources, such as the bootstrap script
  permissions, the dynamic agent private IP, and a subnet NSG association, are
  listed in [`REVIEW.md`](REVIEW.md#recommendations-for-the-maintainer) for the
  maintainer to decide.

Application deploys are a separate path from this module. See
[`docs/SECRETS.md`](../../docs/SECRETS.md) for how GitHub Actions deploys a
released image with OIDC and how the UI token is rotated.

### Review checklist

- [ ] `terraform fmt -check -recursive`, `terraform init -backend=false`,
      and `terraform validate` pass in `deploy/azure/terraform`.
- [ ] `tflint` and `trivy config` pass, and the three inline trivy
      suppressions in `main.tf` still match the intended design.
- [ ] No `.tfstate`, `.tfplan`, real `terraform.tfvars`, or `.terraform/`
      directory is committed.
- [ ] No token value appears in logs, outputs, or docs.
- [ ] `terraform plan` is reviewed by the maintainer before any apply, to
      confirm that no VM is replaced.
- [ ] Cloud apply, credential setup, and destroy are run only by the maintainer.

## Tear down

Run destroy from the Terraform directory, using the same subscription and
variables that you used for apply.

```sh
cd deploy/azure/terraform
terraform destroy
```

Terraform removes the VMs, their disks, the public IP address, the network
security group, the subnet, the virtual network, and the resource group that it
created. Destroy is a maintainer step.

> **Warning:** production runs on `netweather-agent-1`, which this module
> creates as the default agent VM. `terraform destroy` deletes that VM and its
> disk, including the production database under `/opt/netweather/data`. Do not
> destroy while production runs there unless the maintainer has backed up the
> data and decided to retire the host.

The SSH key pair is not managed here, so delete it yourself if you no
longer need it. The GHCR image and any DNS records are also outside this module.

If you configured remote state, keep the storage account until after destroy
finishes. You can delete it and the state container when you no longer need the
state.
