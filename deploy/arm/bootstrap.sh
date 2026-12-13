#!/bin/bash
# Host bootstrap for the ARM production VM. Run as root on that VM.
# Installs Docker and the compose plugin, a 1 to 2 GB swap file, and a host
# firewall that accepts inbound 2600 from the private VNet subnet only. This
# VM has no public IP; the Caddy edge on the main VM terminates TLS and
# proxies to it over the VNet. The script does not start netweather.
# See docs/MIGRATION_ARM.md.

set -euo pipefail

if [[ "$(id -u)" -ne 0 ]]; then
  echo "bootstrap: run as root" >&2
  exit 1
fi

swap_size_mb="${SWAP_SIZE_MB:-2048}"
if [[ ! "$swap_size_mb" =~ ^[0-9]+$ ]] || ((swap_size_mb < 1024 || swap_size_mb > 2048)); then
  echo "bootstrap: SWAP_SIZE_MB must be an integer from 1024 to 2048" >&2
  exit 1
fi
subnet_cidr="${NETWEATHER_SUBNET_CIDR:-10.240.1.0/24}"

export DEBIAN_FRONTEND=noninteractive

apt-get update
apt-get install -y ca-certificates curl
install -m 0755 -d /etc/apt/keyrings
curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc
chmod a+r /etc/apt/keyrings/docker.asc
# shellcheck disable=SC1091
codename="$(. /etc/os-release && printf '%s' "$VERSION_CODENAME")"
arch="$(dpkg --print-architecture)"
printf 'deb [arch=%s signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu %s stable\n' \
  "$arch" "$codename" > /etc/apt/sources.list.d/docker.list
apt-get update
apt-get install -y docker-ce docker-ce-cli containerd.io docker-compose-plugin ufw
systemctl enable --now docker

if ! swapon --show=NAME --noheadings | grep -qx '/swapfile'; then
  if [[ ! -f /swapfile ]]; then
    fallocate -l "${swap_size_mb}M" /swapfile
    chmod 600 /swapfile
    mkswap /swapfile
  fi
  swapon /swapfile
fi
if ! grep -q '^/swapfile ' /etc/fstab; then
  printf '/swapfile none swap sw 0 0\n' >> /etc/fstab
fi
printf 'vm.swappiness=10\n' > /etc/sysctl.d/99-swappiness.conf
sysctl -p /etc/sysctl.d/99-swappiness.conf

install -d -m 0750 /opt/netweather
install -d -m 0700 /opt/netweather/data
chown 65532:65532 /opt/netweather/data

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [[ -f "${script_dir}/docker-compose.yml" ]]; then
  install -m 0644 "${script_dir}/docker-compose.yml" /opt/netweather/docker-compose.yml
fi
for helper in compare-live-env.sh measure-rss.sh export-live-env.sh; do
  if [[ -f "${script_dir}/${helper}" ]]; then
    install -m 0755 "${script_dir}/${helper}" "/opt/netweather/${helper}"
  fi
done
if [[ ! -f /opt/netweather/.env && -f "${script_dir}/.env.example" ]]; then
  install -m 0600 "${script_dir}/.env.example" /opt/netweather/.env
  echo "bootstrap: wrote /opt/netweather/.env from the example; replace the token and image digests before starting"
fi

# Last, so a dropped SSH session cannot skip Docker or swap. Inbound SSH is
# closed here on purpose. Azure run-command does not need it. Only the private
# VNet subnet may reach the app port; the Caddy edge on the main VM uses it.
# The Azure network security group is unchanged.
ufw default deny incoming
ufw default allow outgoing
ufw allow from "${subnet_cidr}" to any port 2600 proto tcp
ufw --force enable

echo "bootstrap: docker, ${swap_size_mb} MB swap, and firewall (2600 from ${subnet_cidr} only) are in place"
echo "bootstrap: the Caddy edge on the main VM terminates TLS; this host has no public IP"
