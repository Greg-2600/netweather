# netweather Helm chart

This is a **reference chart**, not what cloud init or production applies. The raw
manifests in `deploy/k8s` are the canonical Kubernetes objects used by the Azure
cloud-init deployment and in production. This chart renders the same Deployment,
Service, and PersistentVolumeClaim for local or reference use, but cloud init
does not install it and production does not use Helm.

The chart does not create any Secret and does not contain a token value. Create
the `netweather-auth` Secret yourself before installing; generate the token at
run time and never commit or store it:

```sh
kubectl -n netweather create secret generic netweather-auth \
  --from-literal=token="$(openssl rand -hex 24)"
```

## Local use

Render the chart without a cluster:

```sh
helm template netweather deploy/helm/netweather \
  --namespace netweather --create-namespace
```

Install it against a local cluster such as kind, k3s, or minikube:

```sh
helm install netweather deploy/helm/netweather \
  --namespace netweather --create-namespace
```

The chart creates no cloud resources. It expects a default StorageClass if
persistence is enabled.

## Test it locally

These checks need no production access, cluster credentials, or cloud login.
They render the chart and validate it offline:

```sh
helm lint deploy/helm/netweather
helm template test deploy/helm/netweather
helm template test deploy/helm/netweather | docker run --rm -i ghcr.io/yannh/kubeconform:v0.6.7 -strict -ignore-missing-schemas -summary -
```

These use the same kubeconform image and flags as
`.github/workflows/azure_k3s.yml`. The rendered Deployment should show three
probes on `/healthz` with port `http`, a named port, and a `secretKeyRef` (no
token value). Optionally, apply the rendered output to a local kind or k3d
cluster and curl `/healthz` through a port-forward; never point this at the
production cluster.

## Probes

The app serves `/healthz` without authentication on container port `2600`,
which is named `http` in the chart.

| Probe | Path | Port | Timing |
| --- | --- | --- | --- |
| `startupProbe` | `/healthz` | `http` | Period 5s, failure threshold 30 (up to 150s) |
| `readinessProbe` | `/healthz` | `http` | Initial delay 5s, period 10s, timeout 3s, failure threshold 3 |
| `livenessProbe` | `/healthz` | `http` | Initial delay 15s, period 20s, timeout 3s, failure threshold 3 |

The startup probe gates the other probes during initialization. The readiness
probe removes a pod from Service endpoints without restarting it. The liveness
probe restarts a process that cannot answer a health check.

## Feed environment

Feeds are opt-in. The chart carries the same feed variables as `deploy/k8s`
(`NETWEATHER_FEEDS`, the interval and timeout overrides, the IODA, statuspage,
Atlas, Radar, cloud status, and RIS inputs) under `env` in `values.yaml`, all
empty by default, so an install that sets none polls no feed. Set only what you
need, for example `--set env.NETWEATHER_FEEDS=...`.

The raw manifest reads `NETWEATHER_ATLAS_KEY` and `NETWEATHER_RADAR_TOKEN` from
the optional `netweather-feed-secrets` Secret. In this chart they are plain
`env` values, empty by default. Avoid committing a real key to a values file:
pass it at install time with `--set`, and prefer the raw manifest when you need
the Secret-backed form.

## Upgrading from 0.1.0

Chart 0.2.0 changes the selector labels to `app.kubernetes.io/name` and
`app.kubernetes.io/instance`. Deployment selectors are immutable, so uninstall
the 0.1.0 release and reinstall 0.2.0 instead of upgrading in place.

```sh
helm uninstall netweather --namespace netweather
helm install netweather deploy/helm/netweather \
  --namespace netweather --create-namespace
```

The data claim now has `helm.sh/resource-policy: keep`, so `helm uninstall`
leaves the claim and its data in place. A later `helm install` with the same
release name reuses it. The claim is named `<release>-data`, which for the
example release `netweather` is `netweather-data`. Delete it on purpose with:

```sh
kubectl -n netweather delete pvc netweather-data
```
