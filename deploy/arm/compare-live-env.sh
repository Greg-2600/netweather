#!/bin/bash
# Compare the host .env to the public report from export-live-env.sh.
# Prints non-secret mismatches. Secret mismatches are reported by name only.

set -euo pipefail

if [[ "$#" -ne 2 ]]; then
  echo "usage: compare-live-env.sh <public-report> <host-env>" >&2
  exit 1
fi

public="$1"
envfile="$2"
fail=0

declare -A want_literal=()
declare -A want_secret=()
declare -A want_absent=()
declare -A got=()

while IFS= read -r raw || [[ -n "${raw:-}" ]]; do
  IFS=$'\x1f' read -r kind name rest <<< "${raw//$'\t'/$'\x1f'}"
  case "$kind" in
    literal) want_literal["$name"]="$rest" ;;
    secret) want_secret["$name"]="$rest" ;;
    absent) want_absent["$name"]=1 ;;
    "") ;;
    *)
      echo "compare: bad public report line" >&2
      exit 1
      ;;
  esac
done < "$public"

while IFS= read -r line || [[ -n "$line" ]]; do
  if [[ -z "$line" || "$line" =~ ^[[:space:]]*# ]]; then
    continue
  fi
  key="${line%%=*}"
  val="${line#*=}"
  got["$key"]="$val"
done < "$envfile"

for name in "${!want_literal[@]}"; do
  if [[ -z "${got[$name]+x}" ]]; then
    echo "compare: missing ${name}" >&2
    fail=1
    continue
  fi
  if [[ "${got[$name]}" != "${want_literal[$name]}" ]]; then
    echo "compare: ${name} differs" >&2
    echo "compare: live=${want_literal[$name]}" >&2
    echo "compare: host=${got[$name]}" >&2
    fail=1
  fi
done

for name in "${!want_secret[@]}"; do
  if [[ -z "${got[$name]:-}" ]]; then
    echo "compare: secret ${name} is missing on the host" >&2
    fail=1
    continue
  fi
  hash="$(printf '%s' "${got[$name]}" | sha256sum | awk '{print $1}')"
  if [[ "$hash" != "${want_secret[$name]}" ]]; then
    echo "compare: secret ${name} does not match the live deployment" >&2
    fail=1
  fi
done

for name in "${!want_absent[@]}"; do
  if [[ -n "${got[$name]:-}" ]]; then
    echo "compare: ${name} is set on the host but absent on the live deployment" >&2
    fail=1
  fi
done

for name in "${!got[@]}"; do
  if [[ -n "${want_literal[$name]+x}" || -n "${want_secret[$name]+x}" || -n "${want_absent[$name]+x}" ]]; then
    continue
  fi
  case "$name" in
    NETWEATHER_IMAGE | NETWEATHER_TOR_IMAGE) continue ;;
  esac
  echo "compare: host has ${name}, which the live deployment does not" >&2
  fail=1
done

if [[ "$fail" -ne 0 ]]; then
  exit 1
fi
echo "compare: names and non-secret values match the live deployment"
