#!/usr/bin/env bash
# scripts/deploy_azure_k3s.sh
#
# Remote script for the azure-k3s deploy path. The workflow prepends
# `export VERSION=...` and sends this file to the VM with az vm run-command.
# It updates the netweather and tor images, waits for the rollout, and checks
# the public /healthz endpoint. If any step fails after the pod template
# changed, it rolls the Deployment back to the recorded previous revision,
# waits for it, confirms the restored images, and re-checks /healthz.
#
# The workflow looks for a line that is exactly "deploy: OK". Every failure
# exits non-zero and never prints that line because run-command does not
# propagate the remote exit code.
#
# Usage:
#   VERSION=1.0.1 ./scripts/deploy_azure_k3s.sh
#   VERSION=1.0.1 ./scripts/deploy_azure_k3s.sh --dry-run
#
# Prints no secret values.

set -euo pipefail

: "${VERSION:?VERSION is required}"

if [[ ! "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z.-]+)?$ ]]; then
  echo "deploy: VERSION is not a release version" >&2
  exit 1
fi

APP_IMAGE="ghcr.io/greg-2600/netweather:${VERSION}"
TOR_IMAGE="ghcr.io/greg-2600/netweather-tor:${VERSION}"
HEALTH_URL="https://netweather.westcountytech.com/healthz"

DRY_RUN=0
for arg in "$@"; do
  case "$arg" in
    --dry-run) DRY_RUN=1 ;;
    *) echo "deploy: unknown argument: $arg" >&2; exit 2 ;;
  esac
done

kubectl_cmd() {
  sudo k3s kubectl -n netweather "$@"
}

current_revision() {
  kubectl_cmd get deployment netweather \
    -o jsonpath='{.metadata.annotations.deployment\.kubernetes\.io/revision}'
}

current_image() {
  local container="$1"
  kubectl_cmd get deployment netweather \
    -o jsonpath="{.spec.template.spec.containers[?(@.name==\"${container}\")].image}"
}

health_ok() {
  local health
  if ! health="$(curl -fsS --retry 3 --retry-delay 5 --max-time 15 "$HEALTH_URL")"; then
    return 1
  fi
  printf '%s' "$health" | grep -Eq '"status"[[:space:]]*:[[:space:]]*"ok"'
}

if [ "$DRY_RUN" = "1" ]; then
  echo "DRY: record current deployment revision and netweather/tor images"
  echo "DRY: set image deployment/netweather netweather=${APP_IMAGE} tor=${TOR_IMAGE}"
  echo "DRY: wait for rollout status of deployment/netweather (180s timeout)"
  echo "DRY: check ${HEALTH_URL} reports status ok"
  echo "DRY: on failure roll back to the recorded revision with rollout undo"
  echo "DRY: wait for the restored rollout status and re-check ${HEALTH_URL}"
  exit 0
fi

# Record the revision and both images before changing anything. If one of these
# reads fails the deploy stops here, before the Deployment is touched.
if ! previous_revision="$(current_revision)"; then
  echo "deploy: could not read the current deployment revision" >&2
  exit 1
fi
if ! previous_netweather="$(current_image netweather)"; then
  echo "deploy: could not read the current netweather image" >&2
  exit 1
fi
if ! previous_tor="$(current_image tor)"; then
  echo "deploy: could not read the current tor image" >&2
  exit 1
fi

same_images=0
if [[ "$previous_netweather" == "$APP_IMAGE" && "$previous_tor" == "$TOR_IMAGE" ]]; then
  same_images=1
  echo "deploy: ${VERSION} is already running on both containers"
fi
echo "deploy: current revision is ${previous_revision:-unknown}"

rollback() {
  local now_revision restored_netweather restored_tor
  if [ "$same_images" = "1" ]; then
    echo "deploy: rollback skipped: ${VERSION} was already running" >&2
    return 3
  fi
  if [[ -z "$previous_revision" ]]; then
    echo "deploy: rollback failed: no previous revision was recorded" >&2
    return 1
  fi
  if ! now_revision="$(current_revision)"; then
    echo "deploy: rollback failed: could not read the current deployment revision" >&2
    return 1
  fi
  if [[ "$now_revision" == "$previous_revision" ]]; then
    echo "deploy: rollback skipped: deployment revision did not change from ${previous_revision}" >&2
    return 3
  fi
  echo "deploy: rolling back to revision ${previous_revision}"
  if ! kubectl_cmd rollout undo deployment/netweather \
    --to-revision="${previous_revision}"; then
    echo "deploy: rollback failed: rollout undo failed" >&2
    return 1
  fi
  if ! kubectl_cmd rollout status deployment/netweather --timeout=180s; then
    echo "deploy: rollback failed: restored revision did not become ready" >&2
    return 1
  fi
  if ! restored_netweather="$(current_image netweather)" ||
    ! restored_tor="$(current_image tor)"; then
    echo "deploy: rollback failed: could not read the restored images" >&2
    return 1
  fi
  if [[ "$restored_netweather" != "$previous_netweather" ||
    "$restored_tor" != "$previous_tor" ]]; then
    echo "deploy: rollback failed: restored images do not match the previous revision" >&2
    return 1
  fi
  if ! health_ok; then
    echo "deploy: rollback restored revision ${previous_revision} images, but healthz is still not ok; health is failing for a reason other than the new images" >&2
    return 4
  fi
  echo "deploy: rollback restored revision ${previous_revision}"
  echo "deploy: rollback healthz reports status ok"
  return 0
}

handle_failure() {
  local reason="$1"
  local status=0
  echo "deploy: ${reason}" >&2
  if rollback; then
    echo "deploy: rollback restored the previous revision, but the deploy failed" >&2
  else
    status=$?
    if [ "$status" = "3" ]; then
      echo "deploy: no rollback was performed; the deploy failed" >&2
    elif [ "$status" = "4" ]; then
      echo "deploy: the previous revision images were restored, but healthz is still not ok; the deploy failed" >&2
    else
      echo "deploy: rollback failed" >&2
    fi
  fi
  exit 1
}

if ! kubectl_cmd set image deployment/netweather \
  "netweather=${APP_IMAGE}" \
  "tor=${TOR_IMAGE}"; then
  handle_failure "set image failed"
fi

if ! kubectl_cmd rollout status deployment/netweather --timeout=180s; then
  handle_failure "rollout did not become ready"
fi

if ! health_ok; then
  handle_failure "public healthz did not report status ok"
fi

echo "deploy: image ${VERSION} is rolled out"
echo "deploy: healthz reports status ok"
echo "deploy: OK"
