#!/bin/bash
# Export the live netweather container env from the k3s API into two files.
# Run this on the k3s server. Secret values are written only to the private
# file. They are not printed. Non-secret names and values go to the public
# file so a later compare can check them.
#
# Usage: export-live-env.sh <private-env> <public-report>

set -euo pipefail

if [[ "$#" -ne 2 ]]; then
  echo "usage: export-live-env.sh <private-env> <public-report>" >&2
  exit 1
fi

private="$1"
public="$2"
KUBECONFIG="${KUBECONFIG:-/etc/rancher/k3s/k3s.yaml}"

kube() {
  if [[ -n "${KUBECTL:-}" ]]; then
    "$KUBECTL" "$@"
  else
    k3s kubectl "$@"
  fi
}

kube_n() {
  kube --kubeconfig "$KUBECONFIG" -n netweather "$@"
}

safe_name() {
  [[ "$1" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]]
}

is_secret_name() {
  case "$1" in
    *TOKEN* | *SECRET* | *PASSWORD* | *KEY*) return 0 ;;
    *) return 1 ;;
  esac
}

umask 077
: > "$private"
chmod 600 "$private"
umask 022
: > "$public"
chmod 644 "$public"

write_literal() {
  local name="$1"
  local value="$2"
  local hash
  printf '%s=%s\n' "$name" "$value" >> "$private"
  if is_secret_name "$name"; then
    hash="$(printf '%s' "$value" | sha256sum | awk '{print $1}')"
    printf 'secret\t%s\t%s\n' "$name" "$hash" >> "$public"
    return 0
  fi
  printf 'literal\t%s\t%s\n' "$name" "$value" >> "$public"
}

copy_secret() {
  local name="$1"
  local sname="$2"
  local skey="$3"
  local optional="$4"
  local b64 val hash
  if [[ ! "$sname" =~ ^[A-Za-z0-9._-]+$ || ! "$skey" =~ ^[A-Za-z0-9._-]+$ ]]; then
    echo "export: refusing unsafe secret reference for ${name}" >&2
    return 1
  fi
  if ! b64="$(kube_n get secret "$sname" -o go-template="{{index .data \"${skey}\"}}")"; then
    if [[ "$optional" == "true" ]]; then
      printf 'absent\t%s\n' "$name" >> "$public"
      return 0
    fi
    echo "export: required secret ${sname} for ${name} is missing" >&2
    return 1
  fi
  if [[ -z "$b64" ]]; then
    if [[ "$optional" == "true" ]]; then
      printf 'absent\t%s\n' "$name" >> "$public"
      return 0
    fi
    echo "export: required secret ${sname} has no key ${skey}" >&2
    return 1
  fi
  val="$(printf '%s' "$b64" | base64 -d)"
  printf '%s=%s\n' "$name" "$val" >> "$private"
  hash="$(printf '%s' "$val" | sha256sum | awk '{print $1}')"
  printf 'secret\t%s\t%s\n' "$name" "$hash" >> "$public"
}

# Literal values and secret references. The secret value is not in this output.
env_path='{range .spec.template.spec.containers[0].env[*]}{.name}{"\t"}{.value}{"\t"}{.valueFrom.secretKeyRef.name}{"\t"}{.valueFrom.secretKeyRef.key}{"\t"}{.valueFrom.secretKeyRef.optional}{"\t"}{.valueFrom.configMapKeyRef.name}{"\t"}{.valueFrom.configMapKeyRef.key}{"\n"}{end}'
env_tsv="$(kube_n get deploy netweather -o jsonpath="$env_path")"

while IFS= read -r raw || [[ -n "${raw:-}" ]]; do
  IFS=$'\x1f' read -r name value sname skey sopt cmname cmkey <<< "${raw//$'\t'/$'\x1f'}"
  if [[ -z "${name:-}" ]]; then
    continue
  fi
  if ! safe_name "$name"; then
    echo "export: refusing unsafe env name" >&2
    exit 1
  fi
  if [[ -n "$sname" ]]; then
    copy_secret "$name" "$sname" "$skey" "$sopt"
  elif [[ -n "$cmname" ]]; then
    if [[ ! "$cmname" =~ ^[A-Za-z0-9._-]+$ || ! "$cmkey" =~ ^[A-Za-z0-9._-]+$ ]]; then
      echo "export: refusing unsafe configMapKeyRef for ${name}" >&2
      exit 1
    fi
    value="$(kube_n get configmap "$cmname" -o go-template="{{index .data \"${cmkey}\"}}")"
    write_literal "$name" "$value"
  else
    write_literal "$name" "$value"
  fi
done <<< "$env_tsv"

# envFrom configmaps (values are not secrets) and envFrom secrets (values stay in the private file).
from_path='{range .spec.template.spec.containers[0].envFrom[*]}{.configMapRef.name}{"\t"}{.secretRef.name}{"\n"}{end}'
from_tsv="$(kube_n get deploy netweather -o jsonpath="$from_path")"

while IFS= read -r raw || [[ -n "${raw:-}" ]]; do
  IFS=$'\x1f' read -r cmname sname <<< "${raw//$'\t'/$'\x1f'}"
  if [[ -n "$cmname" ]]; then
    if [[ ! "$cmname" =~ ^[A-Za-z0-9._-]+$ ]]; then
      echo "export: refusing unsafe configmap name" >&2
      exit 1
    fi
    # shellcheck disable=SC2016 # $k and $v belong to the go template, not this shell.
    cm_tsv="$(kube_n get configmap "$cmname" -o go-template='{{range $k, $v := .data}}{{$k}}{{"\t"}}{{$v}}{{"\n"}}{{end}}')"
    while IFS= read -r raw || [[ -n "${raw:-}" ]]; do
      IFS=$'\x1f' read -r key value <<< "${raw//$'\t'/$'\x1f'}"
      if [[ -z "${key:-}" ]]; then
        continue
      fi
      if ! safe_name "$key"; then
        echo "export: refusing unsafe configmap key" >&2
        exit 1
      fi
      write_literal "$key" "$value"
    done <<< "$cm_tsv"
  fi
  if [[ -n "$sname" ]]; then
    if [[ ! "$sname" =~ ^[A-Za-z0-9._-]+$ ]]; then
      echo "export: refusing unsafe secret name" >&2
      exit 1
    fi
    # shellcheck disable=SC2016 # $k and $v belong to the go template, not this shell.
    keys="$(kube_n get secret "$sname" -o go-template='{{range $k, $v := .data}}{{$k}}{{"\n"}}{{end}}')"
    while IFS= read -r key || [[ -n "$key" ]]; do
      if [[ -z "$key" ]]; then
        continue
      fi
      if ! safe_name "$key"; then
        echo "export: refusing unsafe secret key ${sname}" >&2
        exit 1
      fi
      copy_secret "$key" "$sname" "$key" false
    done <<< "$keys"
  fi
done <<< "$from_tsv"

echo "export: wrote ${private} (mode 600) and ${public}"
echo "export: secret values were written only to the private file"
