# Review of the live Azure Terraform module (issue #10)

This review covers every file in `deploy/azure/terraform`. It records what I
found and what I changed. Nothing here was applied to Azure. I did not run
`terraform apply`, `plan`, or `destroy`, and I did not use any Azure
credentials.

`deploy/azure/terraform` is the live module, so I only made changes that
cannot alter, rename, or replace a live resource: variable validations and
description text in `variables.tf`, plus documentation. `main.tf`,
`versions.tf`, `outputs.tf`, both cloud init templates, and the lock file
are unchanged. Anything that would change live state, replace a VM, or needs a
maintainer decision is listed as a recommendation.

## Summary

| ID | Severity | Where | Finding | Outcome |
| --- | --- | --- | --- | --- |
| R1 | High | `deploy/azure/README.md` lines 3-21 and 272-289 | Production now runs Docker Compose on `netweather-agent-1`, which this module creates as the default agent. `terraform destroy` would delete that VM and its disk, including the production database under `/opt/netweather/data`. The tear down section did not say this. | README warning added here. Whether and when to destroy stays a maintainer decision. |
| R2 | Medium | `deploy/azure/terraform/variables.tf` lines 78-87, `main.tf` lines 66-90 | `app_allowed_cidr` defaults to `*`, so ports 80 and 443 accept traffic from every internet source. This is intended for a public site. The description did not say so. | Description clarified here. The default is unchanged. Narrowing it is a maintainer decision. |
| R3 | Medium | `main.tf` lines 5-8, 151-163, 221-225 | Terraform state stores the k3s join token from `random_password.k3s_token` and the base64 `custom_data` of each VM, which contains that token. State can also hold the SSH public key and resource IDs. | Explained below. No state, plan, or tfvars file is tracked. |
| R4 | Medium | `cloud_init.yaml.tftpl` lines 9-10 and 28, `cloud_init_agent.yaml.tftpl` lines 8-9 and 28 | Both bootstrap scripts contain the k3s join token and are written with `permissions: "0755"`, so any local account on the VM can read the token. | Recommended for maintainer. Editing a template changes `custom_data`, which replaces the VM. |
| R5 | Medium | `cloud_init.yaml.tftpl` lines 29 and 32-37, `cloud_init_agent.yaml.tftpl` lines 34-39 | The scripts run under `/bin/sh` with `set -eu`, which has no `pipefail`. If `curl -sfL https://get.k3s.io` fails, the pipeline can still report success. The server's wait for the API (90 tries, 2 seconds apart) falls through without an error when it times out. The k3s install script is downloaded and run without a pinned version or checksum. | Recommended for maintainer, for the next planned VM replacement. |
| R6 | Medium | `main.tf` lines 169-181 | The agent NIC gets a dynamic private IP. The `depends_on` only keeps it from taking the server's `10.240.1.4`. Production's Caddy and Prometheus point at `10.240.1.5`, which Azure does not promise to hand out again if the agent NIC is recreated. | Recommended for maintainer. Consider a static agent IP if those services depend on `.5`. |
| R7 | Low | `variables.tf` | Most variables had no validation, so typos such as a CIDR without a prefix or a port outside 1-65535 only failed later in Azure. | Validations added here (see below). |
| R8 | Low | `versions.tf` lines 2-12, `.terraform.lock.hcl` | Terraform `>= 1.5.0` is fine: the newest feature used is a `precondition`, which needs 1.2 or newer. The azurerm range `>= 4.0, < 5.17` allows both major version 4 and 5, while the lock file pins 5.16.0. The upper bound stops the next minor release from arriving unreviewed. The lock file is current for the range. | No change. Narrowing the lower bound to 5.x is a maintainer choice. |
| R9 | Low | `main.tf` lines 118-121 and 184-189 | The NSG is attached to the server NIC and to each agent NIC, but not to the subnet. Every current NIC is covered, so this is only defense in depth for NICs added later. | Recommended for maintainer. A subnet association is a new resource in live state. |
| R10 | Low | `main.tf` lines 43-45 | The subnet turns on default outbound access so agents without a public IP can reach the internet. Azure is retiring default outbound access for new virtual networks. | Recommended for maintainer. Watch for Azure changes. Any fix, such as a NAT gateway, costs money. |
| R11 | Low | `variables.tf` lines 272-276 | The default `netweather_image` is `ghcr.io/greg-2600/netweather:1.0.1`, which is older than current releases. It only matters when a VM is first created or replaced. | No change. Changing it changes `custom_data` and replaces the server VM. |
| R12 | Low | `variables.tf` lines 283-287, `cloud_init.yaml.tftpl` lines 46 and 58-60 | The default `manifest_base_url` follows the `main` branch, so a replaced VM applies whatever manifests are on `main` at boot. Downloads have no checksum. | Description now says this. Pinning to a tag or commit is a maintainer decision, because it replaces the VM. |
| R13 | Low | `cloud_init.yaml.tftpl` lines 49-52 | Cloud init builds the Tor image name by splitting the main image on `:`. A digest reference (`@sha256:`) would produce a broken Tor image. | Validation now requires a tag. |
| R14 | Low | `main.tf` lines 23-34 | The overlap check compares only the first two octets of `vnet_cidr` with the k3s CIDRs. It does not check that `subnet_cidr` is inside `vnet_cidr`, or that `server_private_ip` is inside `subnet_cidr`. With the defaults this is fine. | Recommended for maintainer. A stricter precondition is safe for state but changes plan-time behavior. |
| R15 | Info | `main.tf` lines 74, 87, 113 | The three inline trivy suppressions from commit 321a1fa are narrow and sit directly above the flagged attribute. Two cover the intentional public HTTP and HTTPS rules (AVD-AZU-0047). One covers the server's stable public IP (AVD-AZU-0076). | No change. trivy still reports 0 findings. |
| R16 | Info | `main.tf`, `variables.tf` lines 294-300 | Resource names are fixed (`netweather-rg`, `netweather-vnet`, `netweather-subnet`, `netweather-nsg`, `netweather-public-ip`, `netweather`, `netweather-agent-N`). Docs and the deploy role scope refer to them, so renaming would break things. Two copies of the module in one subscription would collide. Tags go on every resource that supports tags, but the subnet resource has no tags. | No change. Keep one deployment per subscription, or override names only for a separate test deployment. |
| R17 | Info | `cloud_init.yaml.tftpl` lines 41-44 | The UI token is created only if the `netweather-auth` Secret is missing. It is 24 random bytes in hex, stored in the Secret, and never echoed. No output, README, or doc prints a token value. The README and `docs/SECRETS.md` only show the command that reads it. | No change. |
| R18 | Info | `variables.tf` lines 188-197 | `public_ip_sku` accepts `Basic` and `Standard`, and defaults to `Standard`. | `Basic` stays accepted so older values files keep working. The description now says so. |
| R19 | Info | `terraform/.gitignore`, `terraform.tfvars.example` | `.gitignore` excludes `.terraform/`, `*.tfstate*`, `*.tfplan`, `*.tfvars` (except the example), and crash logs. The example file holds only placeholders. | No change. `git ls-files` shows no state, plan, tfvars, or credential file. |
| R20 | Info | `outputs.tf` | No output exposes the k3s token, the UI token, or `custom_data`. | No change. |

## Network exposure

- SSH (port 22) is allowed only from `ssh_allowed_cidr` (`main.tf` lines
  54-64). The variable is required and has no default, so an operator must pick
  a source. It now rejects values that are not a CIDR block, and also `*`,
  `0.0.0.0/0`, `::/0`, and any other `/0` range, so SSH cannot be opened to
  every source.
- HTTP and HTTPS are allowed from `app_allowed_cidr`, which defaults to `*`
  (`main.tf` lines 66-90). This is intentional for the public site, and the two
  trivy suppressions say so. Anyone who wants to limit access can set a CIDR.
  Changing the default would change the live NSG rules, so I left it alone.
- Port 6443 is not opened. Agents reach the API server over the virtual network,
  which the default `AllowVnetInBound` rule allows.
- The NSG is attached to each NIC, not to the subnet (R9).

## State handling

Terraform state records every managed resource with its attributes as they were
last read. For this module that includes:

- `random_password.k3s_token.result`, the k3s join token. Anyone with this
  token and network access to the API server can join a node to the cluster.
- The `custom_data` of the server and agent VMs. It is the base64 cloud init,
  which contains the same join token.
- The SSH public key, resource IDs, and IP addresses.

State is therefore sensitive even though it holds no Azure password. Rules:

- Never commit `terraform.tfstate`, `terraform.tfstate.backup`, saved plan
  files (`*.tfplan`), or a real `terraform.tfvars`. The module's
  `.gitignore` already excludes them.
- Keep local state on the operator machine, as `docs/SECRETS.md` describes.
- `versions.tf` lines 15-23 show a commented optional `azurerm` backend and
  say that no credentials belong in the file. If remote state is adopted, the
  storage account should be private and encrypted, with access limited to the
  maintainer. Creating it is a maintainer step. This review did not create or
  request any storage account or credential.

## Cloud init and secrets

- **Quoting.** Template values are placed inside double quotes or single
  quotes in the shell scripts. The new validations keep `ingress_host`,
  `acme_email`, and `app_node_arch` to characters that cannot break that
  quoting or the `sed` replacements.
- **Image substitution.** `cloud_init.yaml.tftpl` lines 62-63 replace the
  `ghcr.io/OWNER/...` placeholders with `netweather_image` and the derived
  Tor image. The placeholders still match `deploy/k8s/deployment.yaml` lines
  29 and 149.
- **Manifest base URL.** The manifests are downloaded from
  `manifest_base_url` with `curl -fsSL`, so a failed download stops the
  script (R12).
- **Secret creation.** The `netweather-auth` Secret is created only when it
  is missing, so a rerun keeps the existing token (R17).
- **Failure behavior.** `set -eu` stops on most errors, but not inside
  pipelines, and the server's API wait can time out quietly (R5). The agent
  retries for up to 180 tries and then exits 1 with a message.
- **UI token.** The generated UI token is never printed by cloud init, stored
  in Terraform state, exposed by an output, or written in docs (R17).
- **Join token.** The k3s join token is readable by local users on each VM
  because the scripts are mode 0755 (R4). It is also in state (R3).

## Versions and lock file

- `required_version = ">= 1.5.0"` matches the README prerequisite. CI uses
  Terraform 1.10.5.
- `azurerm` is `>= 4.0, < 5.17`. The lock file records 5.16.0, which
  Dependabot set on Dec 11 (commit 33a4ecd), and the matching constraint.
- `random` is `>= 3.0`, locked at 3.9.1.
- The lock file should only be changed by `terraform init -upgrade` or
  Dependabot, never by hand.

## Variables

| Variable | Default | Check | Outcome |
| --- | --- | --- | --- |
| `ssh_allowed_cidr` | required | Must be a CIDR block, and not `*`, `0.0.0.0/0`, `::/0`, or another `/0` range | Validation added |
| `app_allowed_cidr` | `*` (open) | Must be `*` or a CIDR block | Validation and clearer description added. Default unchanged |
| `ssh_public_key` | required | Must look like an OpenSSH public key (`ssh-`, `ecdsa-`, or `sk-` security key), not a private key | Validation added |
| `public_ip_sku` | `Standard` | `Basic` or `Standard` | Description clarified |
| `server_vm_size`, `agent_vm_size` | free student sizes | None. Azure checks the size | No change |
| `root_disk_size_gb` | 64 | Whole number above zero | Validation added |
| `auto_shutdown_enabled` | `false` | Boolean | `auto_shutdown_time` must be HHMM, and the time zone must not be empty |
| `agent_count` | 1 | Was zero or greater | Now also a whole number |
| network CIDRs and `server_private_ip` | see file | Must be CIDR blocks, and an IPv4 address | Validations added |
| `app_http_port`, `app_https_port` | 80, 443 | 1-65535 | Validations added |
| `netweather_image` | `...:1.0.1` | Must include a tag, not a digest | Validation added |
| `manifest_base_url` | `main` branch | Must be an https URL | Validation added |

The new validations check the format only. They accept every default and the
values in `terraform.tfvars.example`, so an existing values file keeps
working as long as its values are well formed. They accept one CIDR per
variable, which is what the NSG rules use.

## README checks

- **Cost note:** still matches the module. The defaults are one
  `Standard_B2ats_v2` server, one `Standard_B2pts_v2` agent, two 64 GiB
  Premium SSD disks, one Standard static public IP, and no NAT gateway or load
  balancer. I added a note that stopping a VM does not release the public IP or
  delete its disk.
- **Memory note:** still matches the k3s templates, which create a 2 GiB swap
  file and set `vm.swappiness=10`. It now says it describes the k3s rollback
  path.
- **Destroy path:** `terraform destroy` still removes what the module
  created. The section now warns that this includes `netweather-agent-1`,
  which runs production.

## Recommendations for the maintainer

1. Before any `terraform destroy`, back up the production database on
   `netweather-agent-1` and confirm the rollback path is no longer needed.
2. When a VM replacement is next planned, write the bootstrap scripts with mode
   `0700`, download the k3s installer to a file before running it, and make
   the server fail if the API never becomes ready.
3. Decide whether the agent private IP should be static so Caddy and Prometheus
   keep reaching `10.240.1.5`.
4. Decide whether `app_allowed_cidr` should stay open to every source.
5. Consider pinning `manifest_base_url` and the default `netweather_image`
   to a release, accepting that this replaces the server VM.
6. Consider attaching the NSG to the subnet as well, and plan for the
   retirement of default outbound access.
7. Consider narrowing the azurerm lower bound to 5.x, and keep the lock file
   updated through Dependabot.
8. Consider a stricter network overlap and containment check.
