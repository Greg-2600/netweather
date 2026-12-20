#!/bin/bash
# Record netweather RSS for a running process and the database file it opened.
# Exits 1 when the file is too small to be the production database, or when
# VmRSS exceeds the 600 MB gate. The gate is RSS_LIMIT_MB, default 600. Run
# this on the Arm VM before the host is trusted with production traffic.

set -euo pipefail

if [[ "$#" -ne 2 ]]; then
  echo "usage: measure-rss.sh <pid> <database-file>" >&2
  exit 1
fi

pid="$1"
db="$2"
status="${PROC_STATUS:-/proc/${pid}/status}"
limit_mb="${RSS_LIMIT_MB:-600}"
limit_kb=$((limit_mb * 1024))
min_bytes="${MIN_DB_BYTES:-$((50 * 1024 * 1024))}"

if [[ ! "$pid" =~ ^[0-9]+$ ]]; then
  echo "measure: pid must be numeric" >&2
  exit 1
fi
if [[ ! "$limit_mb" =~ ^[0-9]+$ ]]; then
  echo "measure: RSS_LIMIT_MB must be numeric" >&2
  exit 1
fi
if [[ ! -f "$db" || ! -r "$status" ]]; then
  echo "measure: database or process status is missing" >&2
  exit 1
fi

bytes="$(stat -c %s "$db")"
rss="$(awk '/^VmRSS:/ {print $2}' "$status")"
anon="$(awk '/^RssAnon:/ {print $2}' "$status")"
echo "measure: database_bytes ${bytes}"
echo "measure: VmRSS_kB ${rss:-missing}"
echo "measure: RssAnon_kB ${anon:-missing}"

if [[ "$bytes" -lt "$min_bytes" ]]; then
  echo "measure: database is under ${min_bytes} bytes; this is not the production copy" >&2
  exit 1
fi
if [[ -z "$rss" || "$rss" -gt "$limit_kb" ]]; then
  echo "measure: VmRSS exceeds the ${limit_mb} MB gate" >&2
  exit 1
fi
echo "measure: VmRSS is within ${limit_mb} MB"
