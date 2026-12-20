# Monitoring

This page covers Prometheus metrics, where they are scraped now, and the
independent public uptime check. It contains no token values.

## Overview

netweather serves Prometheus text on `/metrics` on the same listener as
`/healthz`: port `2600`. The endpoint is enabled only when
`NETWEATHER_METRICS=true` and requires `Authorization: Bearer <token>`.

The metrics are fleet-level aggregates only. There are no per-target labels, so
a scrape cannot multiply cardinality or expose the target list. Feed freshness
carries only the feed name, never an event payload.

Production layout after the k3s cutover:

- **App host:** `netweather-agent-1`, Docker Compose, private `10.240.1.5`,
  no public IP. `netweather` publishes 2600 on `127.0.0.1` and on the private
  bind only.
- **Monitoring host:** the main VM `netweather`. Prometheus runs in Compose
  there (the stack lives in the **oobir** repo under `deploy/azure-compose`)
  and scrapes the app over the VNet.
- **TLS edge:** Caddy in the same main-VM Compose stack terminates TLS for
  `netweather.westcountytech.com` and proxies to `10.240.1.5:2600`.

The k8s `ServiceMonitor` and `PrometheusRule` in `deploy/k8s/monitoring` stay
in this repository for rollback. They are no longer applied by production.

## Enable metrics

Set `NETWEATHER_METRICS=true` in the host `.env` on the Arm VM. The example
`deploy/arm/.env.example` and the live deployment both set it.

The deploy workflow only swaps pinned image digests, so an env change is a
host edit followed by a restart:

```sh
cd /opt/netweather
docker compose --env-file .env -f docker-compose.yml up -d --force-recreate
```

The reference Helm chart is a renderer only and is not part of production.

## Where the token comes from and how the scrape authenticates

`/metrics` uses the same UI token as the rest of the authenticated surface.
After cutover the token is the `NETWEATHER_UI_TOKEN` value in
`/opt/netweather/.env` on the Arm VM, mode 600. It is never committed and never
printed.

Prometheus on the main VM reads that token from the compose secret/env for the
monitoring stack and sends it as a bearer token. Configure the scrape as:

```yaml
scrape_configs:
  - job_name: netweather
    scheme: http
    static_configs:
      - targets: ["10.240.1.5:2600"]
        labels:
          namespace: netweather
    metrics_path: /metrics
    authorization:
      type: Bearer
      credentials_file: /run/secrets/netweather_ui_token
```

The `job` label is `netweather` (from `job_name`) and the static label
`namespace=netweather` keeps the existing alert expressions and dashboards
matching without edits. Do not put a token value in a manifest, a test, or
this repository.

If you keep a copy of the token for the monitoring stack, mount it as a file
with mode 0400 owned by the Prometheus user and point `credentials_file` at it.

## Alerts in the Compose layout

The app metrics and the open-incident alert do not change:

| Alert | Expression in words | For | Why |
|---|---|---|---|
| `NetweatherDown` | `up{job="netweather"}` is 0, or the series is absent | 5m | Scrape target is down, the token was rejected, or metrics are disabled |
| `NetweatherHealthzFailing` | blackbox probe of `/healthz` fails | 5m | The process is up but the public health document is not ok |
| `NetweatherIncidentsOpenRising` | open incidents rose by at least 10 over the last hour | 15m | A sustained rise in open incidents; tune the threshold |
| `NetweatherFeedStale` | `time() - netweather_feed_last_success_timestamp_seconds{job="netweather"} > 1800` | 10m | A configured feed has not succeeded for 30 minutes, so its evidence is stale |

### Feed freshness

The existing feed-state read is also exported, so a feed that silently stops
answering can alert even when nobody opens `/feeds`.

| Metric | Meaning |
|---|---|
| `netweather_feed_last_success_timestamp_seconds{feed}` | Unix time of that feed's last successful poll, or `0` if it has only ever failed |
| `netweather_feed_consecutive_failures{feed}` | The current consecutive failure count |

Rows come from the same `feed_state` read as the `/feeds` page and the API. A
feed that has not run yet has no row and therefore no series. `/feeds` calls a
feed stale after 30 minutes without a success; the alert above mirrors that
default. If a feed has a slower `NETWEATHER_FEED_INTERVALS` override, widen the
threshold to roughly three of that feed's intervals. The alerts only need the
two metrics above; the scrape and token setup are unchanged.

With k3s gone there is no kube-state-metrics
`kube_deployment_status_replicas_available` series. The old
`NetweatherHealthzFailing` expression that read that series is replaced in the
main-VM Compose stack by a blackbox exporter probe of
`https://netweather.westcountytech.com/healthz` (or the private
`http://10.240.1.5:2600/healthz`). Keep the same alert name, `for`, severity,
and annotations so Alertmanager routing is unchanged.

The k8s PrometheusRule still contains the kube-state-metrics form because the
manifests are kept for rollback. Do not apply it after cutover.

## Independent uptime check

`.github/workflows/uptime.yml` runs every 15 minutes and on
`workflow_dispatch`. It makes one unauthenticated request to the public
`https://netweather.westcountytech.com/healthz` URL and fails on any status
other than 200. It uses no credentials, no checkout, and no third-party
actions. This path still goes through the main-VM Caddy edge.

Run it manually from Actions, then **uptime**, then **Run workflow**. GitHub
emails the repository owners when a scheduled run fails. GitHub may delay
scheduled runs, and scheduled workflows are paused after 60 days without
repository activity. This check complements, but does not replace, the
in-Compose alerts.

## Dashboard / PromQL query set

Use these queries in Grafana or another Prometheus-compatible dashboard. All of
them use metrics that netweather actually exports and keep matching through the
`job` and `namespace` labels above.

| Panel | PromQL |
|---|---|
| Targets by state | `sum by (state) (netweather_targets{job="netweather"})` |
| Share of targets down | `sum(netweather_targets{state="down",job="netweather"}) / sum(netweather_targets{job="netweather"})` |
| Blocked share | `netweather_blocked_share{job="netweather"}` |
| Probe rate | `netweather_probe_rate_per_second{job="netweather"}` |
| Open incidents | `netweather_incidents_open{job="netweather"}` |
| Unmeasurable targets | `netweather_unmeasurable_targets{job="netweather"}` |
| Targets by class | `netweather_targets_class{job="netweather"}` |
| Top ASN share | `netweather_top_asn_share{job="netweather"}` |
| Feed staleness | `time() - netweather_feed_last_success_timestamp_seconds{job="netweather"}` |
| Feed consecutive failures | `netweather_feed_consecutive_failures{job="netweather"}` |

## Test locally

You do not need production access to check the metric surface.

Run the Go manifest tests:

```sh
go test ./cmd/netweather/ -run 'Kubernetes|ServiceMonitor|Prometheus|Uptime'
```

Validate the rollback custom resources and rules with kubeconform and
promtool. The CRD schema location is the same one the `monitoring` CI job uses:

```sh
crd_catalog="https://raw.githubusercontent.com/datreeio/CRDs-catalog"
crd_catalog+="/a156431e79b70bc42c4a280a90abc1d5f1045e69"
crd_catalog+="/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json"
kubeconform -strict -summary \
  -schema-location default \
  -schema-location "$crd_catalog" \
  deploy/k8s/monitoring/servicemonitor.yaml \
  deploy/k8s/monitoring/prometheusrule.yaml
tmp="$(mktemp -d)"
python - "$tmp" <<'PY'
import sys
from pathlib import Path

import yaml

out = Path(sys.argv[1]) / "rules.yaml"
with open("deploy/k8s/monitoring/prometheusrule.yaml", encoding="utf-8") as handle:
    rule = yaml.safe_load(handle)
out.write_text(yaml.safe_dump(rule["spec"], sort_keys=False), encoding="utf-8")
PY
cp deploy/prometheus-tests/alerts_test.yaml "$tmp/"
(cd "$tmp" && promtool check rules rules.yaml && promtool test rules alerts_test.yaml)
```

For a local scrape check, start the compose stack with a throwaway token and
send it with curl without echoing it:

```sh
LOCAL_TOKEN="$(openssl rand -hex 24)"
NETWEATHER_UI_TOKEN="$LOCAL_TOKEN" NETWEATHER_METRICS=true \
  docker compose -f compose.yaml up -d netweather
sleep 3
curl -fsS -H "Authorization: Bearer $LOCAL_TOKEN" http://127.0.0.1:2600/metrics | head
docker compose -f compose.yaml down
unset LOCAL_TOKEN
```

Never use the production token for a local check.

## What is not covered

- Alertmanager routing and notification policy are the maintainer's
  responsibility.
- The blackbox exporter container lives in the main-VM Compose stack, not in
  this repository.
