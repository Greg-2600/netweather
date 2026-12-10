# Monitoring

This page covers Prometheus metrics, the ServiceMonitor and PrometheusRule that
scrape and alert on them, and the independent public uptime check. It contains
no token values.

## Overview

netweather serves Prometheus text on `/metrics` on the same listener as
`/healthz`: container port `2600`, named port `http`. The endpoint is enabled
only when `NETWEATHER_METRICS=true` and requires
`Authorization: Bearer <token>`.

The metrics are fleet-level aggregates only. There are no per-target labels, so
a scrape cannot multiply cardinality or expose the target list. The raw
manifests in `deploy/k8s` are canonical; the Helm chart is not part of this
deployment path.

## Enable metrics

Set `NETWEATHER_METRICS=true` on the `netweather` container. The raw manifest
`deploy/k8s/deployment.yaml` already sets it.

The deploy workflow only changes image tags with `kubectl set image`, so a
changed manifest does not reach the live cluster by itself. A maintainer
enables it on the running deployment:

```sh
kubectl -n netweather set env deployment/netweather NETWEATHER_METRICS=true
kubectl -n netweather rollout status deployment/netweather --timeout=180s
```

The reference Helm chart does not enable metrics by default. If you install it,
add `--set-string env.NETWEATHER_METRICS=true` (or set it under `env` in your
values file).

## Where the token comes from and how the scrape authenticates

`/metrics` uses the same UI token as the rest of the authenticated surface. The
token lives in the Kubernetes Secret `netweather-auth`, key `token`, in
namespace `netweather`.

The ServiceMonitor references that Secret directly:

```yaml
authorization:
  type: Bearer
  credentials:
    name: netweather-auth
    key: token
```

The Prometheus Operator reads the Secret and writes the bearer token into the
scrape configuration. There is no second copy of the token, and no token value
belongs in a manifest, a test, or this repository.

## Apply the scrape objects

**This is a maintainer step.** Applying these objects to the live cluster is not
automated by this repository.

Prerequisites:

- The Prometheus Operator CRDs (`monitoring.coreos.com/v1`).
- kube-state-metrics for the `kube_deployment_status_replicas_available` series.
- A Prometheus that selects the `netweather` namespace and these objects. With
  kube-prometheus-stack the Prometheus uses `serviceMonitorSelector` and
  `ruleSelector` labels such as `release: <name>`, so add that label when
  applying.

```sh
kubectl apply -f deploy/k8s/monitoring/servicemonitor.yaml \
  -f deploy/k8s/monitoring/prometheusrule.yaml
```

Cloud init applies an explicit list of files from `deploy/k8s` and is not
recursive, so it never applies `deploy/k8s/monitoring`.

## Rotate the token without editing manifests

Rotation is the same as the UI token rotation in
[`SECRETS.md`](SECRETS.md). Create a new token, apply the Secret, and restart
the pods:

```sh
new_token="$(openssl rand -hex 24)"
sudo k3s kubectl -n netweather create secret generic netweather-auth \
  --from-literal=token="$new_token" --dry-run=client -o yaml \
  | sudo k3s kubectl apply -f -
unset new_token
sudo k3s kubectl -n netweather rollout restart deployment/netweather
sudo k3s kubectl -n netweather rollout status deployment/netweather --timeout=180s
```

No manifest changes are needed. The Operator picks up the new Secret value and
rewrites the scrape configuration. Expect `up == 0` for about a minute during
the restart, which is shorter than the 5m alert delay.

## Alerts

`deploy/k8s/monitoring/prometheusrule.yaml` defines one group, `netweather`,
with three alerts.

| Alert | Expression in words | For | Why |
|---|---|---|---|
| `NetweatherDown` | `up` for the job is 0, or the `up` series is absent | 5m | Scrape target is down, the token was rejected, metrics are disabled, or no ServiceMonitor is selected |
| `NetweatherHealthzFailing` | available replicas for the deployment is 0 | 5m | The pod only counts as available while the `/healthz` readiness probe passes; needs kube-state-metrics |
| `NetweatherIncidentsOpenRising` | open incidents rose by at least 10 over the last hour | 15m | A sustained rise in open incidents; the threshold is a starting point to tune |

The external uptime workflow is the independent check that does not depend on
in-cluster scraping.

## Independent uptime check

`.github/workflows/uptime.yml` runs every 15 minutes and on
`workflow_dispatch`. It makes one unauthenticated request to the public
`https://netweather.westcountytech.com/healthz` URL and fails on any status
other than 200. It uses no credentials, no checkout, and no third-party actions.

Run it manually from Actions, then **uptime**, then **Run workflow**. GitHub
emails the repository owners when a scheduled run fails. GitHub may delay
scheduled runs, and scheduled workflows are paused after 60 days without
repository activity. This check complements, but does not replace, the
in-cluster alerts.

## Dashboard / PromQL query set

Use these queries in Grafana or another Prometheus-compatible dashboard. All of
them use metrics that netweather actually exports.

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

## Test locally

You do not need production access to check the monitoring objects.

Run the Go manifest tests:

```sh
go test ./cmd/netweather/ -run 'Kubernetes|ServiceMonitor|Prometheus|Uptime'
```

Validate the custom resources and the rules with kubeconform and promtool. The
CRD schema location is the same one the `monitoring` CI job uses:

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

For an optional kind or k3d check, set `NETWEATHER_METRICS=true`, create a local
throwaway token with `openssl`, and send it with curl without echoing it:

```sh
LOCAL_TOKEN="$(openssl rand -hex 24)"
kubectl -n netweather create secret generic netweather-auth \
  --from-literal=token="$LOCAL_TOKEN" --dry-run=client -o yaml | kubectl apply -f -
kubectl -n netweather rollout restart deployment/netweather
kubectl -n netweather rollout status deployment/netweather --timeout=180s
kubectl -n netweather port-forward svc/netweather 2600:80 &
sleep 3
curl -fsS -H "Authorization: Bearer $LOCAL_TOKEN" http://127.0.0.1:2600/metrics | head
kill %1
unset LOCAL_TOKEN
```

Never use the production token for a local check.

## What is not covered

- A blackbox `Probe` for an in-cluster `/healthz` check is optional and needs a
  blackbox exporter.
- Alertmanager routing and notification policy are the maintainer's
  responsibility.
