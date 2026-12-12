#!/bin/bash
# Runs on the ARM VM via az vm run-command. The workflow prepends VERSION,
# APP_REF, TOR_REF, COMPOSE_B64, and CADDY_B64. Prints no secret values.

set -euo pipefail

: "${VERSION:?VERSION is required}"
: "${APP_REF:?APP_REF is required}"
: "${TOR_REF:?TOR_REF is required}"

INSTALL_DIR="${INSTALL_DIR:-/opt/netweather}"
HEALTH_URL="${HEALTH_URL:-http://127.0.0.1:2600/healthz}"
PUBLIC_URL="${PUBLIC_URL:-https://netweather.westcountytech.com/healthz}"
PUBLIC_HOST="${PUBLIC_HOST:-netweather.westcountytech.com}"

pinned() {
  local ref="$1"
  local name="$2"
  [[ "$ref" =~ ^ghcr.io/greg-2600/${name}@sha256:[0-9a-f]{64}$ ]] || return 1
  # The example file uses an all-zero digest so compose can render. It is not
  # an image anyone can roll back to.
  [[ "$ref" != *sha256:0000000000000000000000000000000000000000000000000000000000000000 ]]
}

if [[ ! "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z.-]+)?$ ]]; then
  echo "deploy: VERSION is not a release version" >&2
  exit 1
fi
if ! pinned "$APP_REF" netweather; then
  echo "deploy: APP_REF is not a pinned netweather digest" >&2
  exit 1
fi
if ! pinned "$TOR_REF" netweather-tor; then
  echo "deploy: TOR_REF is not a pinned netweather-tor digest" >&2
  exit 1
fi
if [[ ! -f "${INSTALL_DIR}/.env" ]]; then
  echo "deploy: ${INSTALL_DIR}/.env is missing; copy the host env before deploying" >&2
  exit 1
fi

read_key() {
  local key="$1"
  awk -F= -v key="$key" '$1 == key { print substr($0, index($0, "=") + 1); exit }' "${INSTALL_DIR}/.env"
}

set_key() {
  local key="$1"
  local value="$2"
  local file="${INSTALL_DIR}/.env"
  local tmp
  tmp="$(mktemp)"
  if grep -q "^${key}=" "$file"; then
    awk -v key="$key" -v value="$value" '
      BEGIN { FS = "=" }
      $1 == key { print key "=" value; next }
      { print }
    ' "$file" > "$tmp"
  else
    cat "$file" > "$tmp"
    printf '%s=%s\n' "$key" "$value" >> "$tmp"
  fi
  mv "$tmp" "$file"
  chmod 600 "$file"
}

write_payload() {
  local dest="$1"
  local payload="$2"
  if [[ -z "$payload" ]]; then
    return 0
  fi
  printf '%s' "$payload" | base64 -d > "$dest"
  chmod 644 "$dest"
}

# status_ok reports whether the body is the public health document.
status_ok() {
  local body="$1"
  grep -Eq '"status"[[:space:]]*:[[:space:]]*"ok"' <<<"$body"
}

version_ok() {
  local body="$1"
  grep -Eq "\"version\"[[:space:]]*:[[:space:]]*\"${VERSION}\"" <<<"$body"
}

curl_local() {
  curl -fsS --max-time 15 "$HEALTH_URL"
}

curl_public() {
  curl -fsS --max-time 20 --resolve "${PUBLIC_HOST}:443:127.0.0.1" "$PUBLIC_URL"
}

wait_local_version() {
  local tries="$1"
  local body
  for _ in $(seq 1 "$tries"); do
    if body="$(curl_local)" && status_ok "$body" && version_ok "$body"; then
      return 0
    fi
    sleep 5
  done
  return 1
}

wait_public_version() {
  local tries="$1"
  local body
  for _ in $(seq 1 "$tries"); do
    if body="$(curl_public)" && status_ok "$body" && version_ok "$body"; then
      return 0
    fi
    sleep 5
  done
  return 1
}

wait_local_status() {
  local tries="$1"
  local body
  for _ in $(seq 1 "$tries"); do
    if body="$(curl_local)" && status_ok "$body"; then
      return 0
    fi
    sleep 5
  done
  return 1
}

restore_backup() {
  local newest="" newest_ts="" path base ts db
  shopt -s nullglob
  for path in "${INSTALL_DIR}/data"/netweather.db.pre-migration-v*.db; do
    base="$(basename "$path")"
    ts="$(printf '%s' "$base" | sed -n 's/^netweather\.db\.pre-migration-v[0-9][0-9]*-\([0-9]\{8\}T[0-9]\{6\}Z\)\.db$/\1/p')"
    if [[ -z "$ts" || -z "$before_stamp" ]]; then
      continue
    fi
    if [[ "$ts" < "$before_stamp" ]]; then
      continue
    fi
    if [[ -z "$newest_ts" || "$ts" > "$newest_ts" ]]; then
      newest="$path"
      newest_ts="$ts"
    fi
  done
  shopt -u nullglob
  if [[ -z "$newest" ]]; then
    echo "deploy: no pre-migration backup from this attempt"
    return 0
  fi
  db="${INSTALL_DIR}/data/netweather.db"
  echo "deploy: restoring pre-migration backup"
  rm -f "${db}-wal" "${db}-shm"
  if [[ -f "$db" ]]; then
    mv "$db" "${db}.failed-${before_stamp}"
  fi
  cp "$newest" "$db"
  chown 65532:65532 "$db"
  chmod 600 "$db"
}

prune_repo() {
  local repo="$1"
  local id
  docker image ls --format '{{.CreatedAt}}\t{{.ID}}' "$repo" \
    | sort -r \
    | awk -F '\t' '!seen[$2]++ { print $2 }' \
    | awk 'NR>3' \
    | while read -r id; do
        if [[ -z "$id" ]]; then
          continue
        fi
        docker image rm "$id" || echo "deploy: skipped image ${id}"
      done
}

compose() {
  docker compose --env-file "${INSTALL_DIR}/.env" -f "${INSTALL_DIR}/docker-compose.yml" "$@"
}

prev_app="$(read_key NETWEATHER_IMAGE)"
prev_tor="$(read_key NETWEATHER_TOR_IMAGE)"
before_stamp=""

rollback() {
  if ! pinned "$prev_app" netweather; then
    echo "deploy: no previous digest; stopping the new release"
    compose stop netweather tor || true
    return 1
  fi
  if ! pinned "$prev_tor" netweather-tor; then
    echo "deploy: no previous tor digest; stopping the new release"
    compose stop netweather tor || true
    return 1
  fi
  echo "deploy: rolling back to the previous digest"
  compose stop netweather tor || true
  restore_backup
  set_key NETWEATHER_IMAGE "$prev_app"
  set_key NETWEATHER_TOR_IMAGE "$prev_tor"
  compose up -d --force-recreate --remove-orphans
  if wait_local_status 24; then
    echo "deploy: rollback healthz reports status ok"
    return 0
  fi
  echo "deploy: rollback healthz failed"
  return 1
}

fail() {
  echo "deploy: $1" >&2
  rollback || echo "deploy: rollback did not restore healthz" >&2
  exit 1
}

install -d -m 0750 "$INSTALL_DIR"
write_payload "${INSTALL_DIR}/docker-compose.yml" "${COMPOSE_B64:-}"
write_payload "${INSTALL_DIR}/Caddyfile" "${CADDY_B64:-}"

echo "deploy: pulling ${VERSION}"
set_key NETWEATHER_IMAGE "$APP_REF"
set_key NETWEATHER_TOR_IMAGE "$TOR_REF"
if ! compose pull netweather tor; then
  set_key NETWEATHER_IMAGE "$prev_app"
  set_key NETWEATHER_TOR_IMAGE "$prev_tor"
  echo "deploy: pull failed; image pins restored" >&2
  exit 1
fi

# The release image has no separate migrate command. Opening the database
# applies forward-only SQLite migrations and writes a pre-migration backup
# before it listens on /healthz.
echo "deploy: starting ${VERSION}; migrations run as the process opens the database"
before_stamp="$(date -u +%Y%m%dT%H%M%SZ)"
if ! compose up -d --force-recreate --remove-orphans; then
  fail "compose up failed"
fi
if ! wait_local_version 120; then
  fail "local healthz did not report version ${VERSION}"
fi
if ! wait_public_version 60; then
  fail "public healthz did not report version ${VERSION}"
fi

echo "deploy: pruning old images, keeping the newest 3"
prune_repo "ghcr.io/greg-2600/netweather"
prune_repo "ghcr.io/greg-2600/netweather-tor"

echo "deploy: image ${VERSION} is running"
echo "deploy: healthz reports status ok"
echo "deploy: OK"
