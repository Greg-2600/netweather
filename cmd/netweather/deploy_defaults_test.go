package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func readRepoFile(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(raw)
}

func TestKubernetesEnablesTorByDefault(t *testing.T) {
	t.Parallel()

	var dep struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						Name  string `yaml:"name"`
						Image string `yaml:"image"`
						Ports []any  `yaml:"ports"`
						Env   []struct {
							Name  string `yaml:"name"`
							Value string `yaml:"value"`
						} `yaml:"env"`
					} `yaml:"containers"`
				} `yaml:"spec"`
			} `yaml:"template"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "deploy/k8s/deployment.yaml")), &dep); err != nil {
		t.Fatalf("deployment.yaml: %v", err)
	}

	var app, tor *struct {
		Name  string `yaml:"name"`
		Image string `yaml:"image"`
		Ports []any  `yaml:"ports"`
		Env   []struct {
			Name  string `yaml:"name"`
			Value string `yaml:"value"`
		} `yaml:"env"`
	}
	for i := range dep.Spec.Template.Spec.Containers {
		switch dep.Spec.Template.Spec.Containers[i].Name {
		case "netweather":
			app = &dep.Spec.Template.Spec.Containers[i]
		case "tor":
			tor = &dep.Spec.Template.Spec.Containers[i]
		}
	}
	if app == nil || tor == nil {
		t.Fatalf("containers = %v, want netweather and tor", dep.Spec.Template.Spec.Containers)
	}
	env := map[string]string{}
	for _, e := range app.Env {
		env[e.Name] = e.Value
	}
	if env["NETWEATHER_TOR"] != "true" {
		t.Fatalf("NETWEATHER_TOR = %q, want true", env["NETWEATHER_TOR"])
	}
	if env["NETWEATHER_TOR_SOCKS"] != "127.0.0.1:9050" {
		t.Fatalf("NETWEATHER_TOR_SOCKS = %q, want the loopback sidecar", env["NETWEATHER_TOR_SOCKS"])
	}
	if !strings.Contains(tor.Image, "netweather-tor") {
		t.Fatalf("tor image = %q, want netweather-tor", tor.Image)
	}
	if len(tor.Ports) != 0 {
		t.Fatalf("tor ports = %v, want none", tor.Ports)
	}
}

func TestHelmEnablesTorByDefault(t *testing.T) {
	t.Parallel()

	var values struct {
		Image struct {
			Repository string `yaml:"repository"`
			Tag        string `yaml:"tag"`
		} `yaml:"image"`
		Tor struct {
			Enabled bool `yaml:"enabled"`
			Image   struct {
				Repository string `yaml:"repository"`
				Tag        string `yaml:"tag"`
			} `yaml:"image"`
			Resources map[string]any `yaml:"resources"`
		} `yaml:"tor"`
		Resources map[string]any `yaml:"resources"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "deploy/helm/netweather/values.yaml")), &values); err != nil {
		t.Fatalf("values.yaml: %v", err)
	}
	if !values.Tor.Enabled {
		t.Fatal("tor.enabled = false, want the default install to enable Tor")
	}
	if values.Tor.Image.Repository == "" && values.Image.Repository == "" {
		t.Fatal("both tor and main image repositories are empty")
	}
	if len(values.Tor.Resources) == 0 || len(values.Resources) == 0 {
		t.Fatal("main and tor resources must both have defaults")
	}

	tmpl := readRepoFile(t, "deploy/helm/netweather/templates/deployment.yaml")
	for _, want := range []string{"if .Values.tor.enabled", "NETWEATHER_TOR_SOCKS", "name: tor", "printf \"%s-tor\""} {
		if !strings.Contains(tmpl, want) {
			t.Fatalf("Helm deployment template lacks %q", want)
		}
	}
}

func TestCloudInitDerivesTheTorImageTag(t *testing.T) {
	t.Parallel()

	script := readRepoFile(t, "deploy/azure/terraform/cloud_init.yaml.tftpl")
	for _, want := range []string{"netweather-tor:$(printf", "ghcr.io/OWNER/netweather-tor:latest|$tor_image"} {
		if !strings.Contains(script, want) {
			t.Fatalf("cloud init lacks %q", want)
		}
	}
}

var feedEnvironmentVariables = []string{
	"NETWEATHER_FEEDS",
	"NETWEATHER_FEED_INTERVALS",
	"NETWEATHER_FEED_TIMEOUTS",
	"NETWEATHER_IODA_LOOKBACK",
	"NETWEATHER_IODA_LEVEL_LIMIT",
	"NETWEATHER_IODA_SUMMARY_URL",
	"NETWEATHER_IODA_URL",
	"NETWEATHER_STATUSPAGE_URLS",
	"NETWEATHER_ATLAS_MEASUREMENTS",
	"NETWEATHER_ATLAS_URL",
	"NETWEATHER_ATLAS_KEY",
	"NETWEATHER_RADAR_TOKEN",
	"NETWEATHER_RADAR_URL",
	"NETWEATHER_AWS_STATUS_URL",
	"NETWEATHER_GCP_STATUS_URL",
	"NETWEATHER_AZURE_STATUS_URL",
	"NETWEATHER_RIS_ASNS",
	"NETWEATHER_RIS_URL",
	"NETWEATHER_RIS_STREAM",
	"NETWEATHER_RIS_WS_URL",
}

type deploymentEnv struct {
	Name      string `yaml:"name"`
	Value     string `yaml:"value"`
	ValueFrom struct {
		SecretKeyRef struct {
			Name     string `yaml:"name"`
			Key      string `yaml:"key"`
			Optional bool   `yaml:"optional"`
		} `yaml:"secretKeyRef"`
	} `yaml:"valueFrom"`
}

func TestKubernetesCarriesFeedEnvironment(t *testing.T) {
	t.Parallel()

	var dep struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						Name string          `yaml:"name"`
						Env  []deploymentEnv `yaml:"env"`
					} `yaml:"containers"`
				} `yaml:"spec"`
			} `yaml:"template"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "deploy/k8s/deployment.yaml")), &dep); err != nil {
		t.Fatalf("deployment.yaml: %v", err)
	}

	var env map[string]deploymentEnv
	for _, c := range dep.Spec.Template.Spec.Containers {
		if c.Name != "netweather" {
			continue
		}
		env = make(map[string]deploymentEnv, len(c.Env))
		for _, e := range c.Env {
			env[e.Name] = e
		}
	}
	if env == nil {
		t.Fatal("netweather container not found")
	}
	for _, name := range feedEnvironmentVariables {
		if _, ok := env[name]; !ok {
			t.Errorf("deployment env is missing %s", name)
		}
	}
	if got := env["NETWEATHER_FEEDS"].Value; got != "" {
		t.Errorf("NETWEATHER_FEEDS = %q, want empty so feeds stay opt-in", got)
	}
	for name, key := range map[string]string{
		"NETWEATHER_ATLAS_KEY":   "atlas-key",
		"NETWEATHER_RADAR_TOKEN": "radar-token",
	} {
		ref := env[name].ValueFrom.SecretKeyRef
		if ref.Name != "netweather-feed-secrets" || ref.Key != key || !ref.Optional {
			t.Errorf("%s secret reference = %+v, want optional netweather-feed-secrets/%s", name, ref, key)
		}
	}
}

func TestHelmCarriesFeedEnvironment(t *testing.T) {
	t.Parallel()

	var values struct {
		Env map[string]string `yaml:"env"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "deploy/helm/netweather/values.yaml")), &values); err != nil {
		t.Fatalf("values.yaml: %v", err)
	}
	for _, name := range feedEnvironmentVariables {
		if _, ok := values.Env[name]; !ok {
			t.Errorf("values.yaml env is missing %s", name)
		}
	}
	if got := values.Env["NETWEATHER_FEEDS"]; got != "" {
		t.Errorf("NETWEATHER_FEEDS = %q, want empty so feeds stay opt-in", got)
	}

	tmpl := readRepoFile(t, "deploy/helm/netweather/templates/deployment.yaml")
	for _, want := range []string{"range $name, $value := .Values.env", "- name: {{ $name }}", "value: {{ $value | quote }}"} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("Helm deployment template lacks %q", want)
		}
	}
}

type helmProbe struct {
	HTTPGet struct {
		Path string `yaml:"path"`
		Port any    `yaml:"port"`
	} `yaml:"httpGet"`
	InitialDelaySeconds int `yaml:"initialDelaySeconds"`
	PeriodSeconds       int `yaml:"periodSeconds"`
	TimeoutSeconds      int `yaml:"timeoutSeconds"`
	FailureThreshold    int `yaml:"failureThreshold"`
}

func TestHelmProbesMatchRawManifest(t *testing.T) {
	t.Parallel()

	var raw struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						Name           string    `yaml:"name"`
						StartupProbe   helmProbe `yaml:"startupProbe"`
						ReadinessProbe helmProbe `yaml:"readinessProbe"`
						LivenessProbe  helmProbe `yaml:"livenessProbe"`
					} `yaml:"containers"`
				} `yaml:"spec"`
			} `yaml:"template"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "deploy/k8s/deployment.yaml")), &raw); err != nil {
		t.Fatalf("deployment.yaml: %v", err)
	}
	var rawApp *struct {
		Name           string    `yaml:"name"`
		StartupProbe   helmProbe `yaml:"startupProbe"`
		ReadinessProbe helmProbe `yaml:"readinessProbe"`
		LivenessProbe  helmProbe `yaml:"livenessProbe"`
	}
	for i := range raw.Spec.Template.Spec.Containers {
		if raw.Spec.Template.Spec.Containers[i].Name == "netweather" {
			rawApp = &raw.Spec.Template.Spec.Containers[i]
			break
		}
	}
	if rawApp == nil {
		t.Fatal("deploy/k8s/deployment.yaml has no netweather container")
	}

	valuesYAML := readRepoFile(t, "deploy/helm/netweather/values.yaml")
	var chart struct {
		Image struct {
			Tag string `yaml:"tag"`
		} `yaml:"image"`
		Env    map[string]string `yaml:"env"`
		Auth   map[string]string `yaml:"auth"`
		Probes struct {
			Path      string    `yaml:"path"`
			Startup   helmProbe `yaml:"startup"`
			Readiness helmProbe `yaml:"readiness"`
			Liveness  helmProbe `yaml:"liveness"`
		} `yaml:"probes"`
	}
	if err := yaml.Unmarshal([]byte(valuesYAML), &chart); err != nil {
		t.Fatalf("values.yaml: %v", err)
	}

	type timing struct {
		initial, period, timeout, failure int
	}
	asTiming := func(p helmProbe) timing {
		return timing{p.InitialDelaySeconds, p.PeriodSeconds, p.TimeoutSeconds, p.FailureThreshold}
	}
	for _, tc := range []struct {
		name  string
		raw   helmProbe
		chart helmProbe
	}{
		{"startup", rawApp.StartupProbe, chart.Probes.Startup},
		{"readiness", rawApp.ReadinessProbe, chart.Probes.Readiness},
		{"liveness", rawApp.LivenessProbe, chart.Probes.Liveness},
	} {
		if got, want := asTiming(tc.chart), asTiming(tc.raw); got != want {
			t.Fatalf("%s probe timings = %+v, want %+v from deploy/k8s/deployment.yaml", tc.name, got, want)
		}
	}
	if chart.Probes.Path != "/healthz" {
		t.Fatalf("probes.path = %q, want /healthz", chart.Probes.Path)
	}

	tmpl := readRepoFile(t, "deploy/helm/netweather/templates/deployment.yaml")
	for _, want := range []string{
		"path: {{ .Values.probes.path }}",
		"port: http",
		"secretKeyRef",
		".Values.containerSecurityContext",
	} {
		if !strings.Contains(tmpl, want) {
			t.Fatalf("Helm deployment template lacks %q", want)
		}
	}
	if !strings.Contains(valuesYAML, "readOnlyRootFilesystem: true") {
		t.Fatal("values.yaml lacks readOnlyRootFilesystem: true")
	}
	numericPort := regexp.MustCompile(`(?m)^\s*port:\s*[0-9]+`)
	if loc := numericPort.FindString(tmpl); loc != "" {
		t.Fatalf("Helm deployment template uses a numeric port for a probe: %q", loc)
	}
	if strings.Contains(tmpl, "NETWEATHER_TOKEN") || strings.Contains(valuesYAML, "NETWEATHER_TOKEN") {
		t.Fatal("Helm chart still references NETWEATHER_TOKEN")
	}
	if len(chart.Auth) != 2 {
		t.Fatalf("auth = %v, want only existingSecret and secretKey", chart.Auth)
	}
	for _, key := range []string{"existingSecret", "secretKey"} {
		if _, ok := chart.Auth[key]; !ok {
			t.Fatalf("auth lacks %q", key)
		}
	}
	if chart.Image.Tag == "" || strings.EqualFold(chart.Image.Tag, "latest") {
		t.Fatalf("image.tag = %q, want a pinned release tag", chart.Image.Tag)
	}
}

func TestHelmChartIsMarkedReference(t *testing.T) {
	t.Parallel()

	readme := strings.ToLower(readRepoFile(t, "deploy/helm/netweather/README.md"))
	for _, want := range []string{"reference", "deploy/k8s", "production", "kubeconform", "helm lint"} {
		if !strings.Contains(readme, want) {
			t.Fatalf("chart README lacks %q", want)
		}
	}
}

func TestHelmChartKeepsTheDataClaim(t *testing.T) {
	t.Parallel()

	pvc := readRepoFile(t, "deploy/helm/netweather/templates/pvc.yaml")
	if !strings.Contains(pvc, "helm.sh/resource-policy: keep") {
		t.Fatal("PVC template lacks helm.sh/resource-policy: keep")
	}
	if !strings.Contains(pvc, "name: {{ .Release.Name }}-data") {
		t.Fatal("PVC template lacks the <release>-data claim name")
	}

	README := strings.ToLower(readRepoFile(t, "deploy/helm/netweather/README.md"))
	for _, want := range []string{"helm.sh/resource-policy: keep", "uninstall", "reuses", "netweather-data", "<release>-data", "kubectl -n netweather delete pvc netweather-data"} {
		if !strings.Contains(README, want) {
			t.Fatalf("chart README upgrade note lacks %q", want)
		}
	}
}

func TestHelmChartRejectsReservedEnvKeys(t *testing.T) {
	t.Parallel()

	tmpl := readRepoFile(t, "deploy/helm/netweather/templates/deployment.yaml")
	if !strings.Contains(tmpl, "fail") {
		t.Fatal("Helm deployment template lacks a fail for reserved env keys")
	}
	for _, want := range []string{"NETWEATHER_UI_TOKEN", "NETWEATHER_TOR", "NETWEATHER_TOR_SOCKS"} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("Helm deployment template fail lacks %s", want)
		}
	}
}

func TestKubernetesEnablesMetrics(t *testing.T) {
	t.Parallel()

	var dep struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						Name string          `yaml:"name"`
						Env  []deploymentEnv `yaml:"env"`
					} `yaml:"containers"`
				} `yaml:"spec"`
			} `yaml:"template"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "deploy/k8s/deployment.yaml")), &dep); err != nil {
		t.Fatalf("deployment.yaml: %v", err)
	}

	env := map[string]string{}
	for _, c := range dep.Spec.Template.Spec.Containers {
		if c.Name != "netweather" {
			continue
		}
		for _, e := range c.Env {
			env[e.Name] = e.Value
		}
	}
	if got := env["NETWEATHER_METRICS"]; got != "true" {
		t.Fatalf("NETWEATHER_METRICS = %q, want true", got)
	}

	var svc struct {
		Spec struct {
			Ports []struct {
				Name string `yaml:"name"`
			} `yaml:"ports"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "deploy/k8s/service.yaml")), &svc); err != nil {
		t.Fatalf("service.yaml: %v", err)
	}
	for _, port := range svc.Spec.Ports {
		if port.Name == "http" {
			return
		}
	}
	t.Fatal("service has no port named http for the ServiceMonitor")
}

func TestServiceMonitorScrapesTheServiceWithTheAuthSecret(t *testing.T) {
	t.Parallel()

	var svc struct {
		Metadata struct {
			Namespace string            `yaml:"namespace"`
			Labels    map[string]string `yaml:"labels"`
		} `yaml:"metadata"`
		Spec struct {
			Ports []struct {
				Name string `yaml:"name"`
			} `yaml:"ports"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "deploy/k8s/service.yaml")), &svc); err != nil {
		t.Fatalf("service.yaml: %v", err)
	}

	raw := readRepoFile(t, "deploy/k8s/monitoring/servicemonitor.yaml")
	var sm struct {
		Kind     string `yaml:"kind"`
		Metadata struct {
			Namespace string            `yaml:"namespace"`
			Labels    map[string]string `yaml:"labels"`
		} `yaml:"metadata"`
		Spec struct {
			JobLabel          string `yaml:"jobLabel"`
			NamespaceSelector struct {
				MatchNames []string `yaml:"matchNames"`
			} `yaml:"namespaceSelector"`
			Selector struct {
				MatchLabels map[string]string `yaml:"matchLabels"`
			} `yaml:"selector"`
			Endpoints []struct {
				Port          string `yaml:"port"`
				Path          string `yaml:"path"`
				Authorization struct {
					Type        string `yaml:"type"`
					Credentials struct {
						Name string `yaml:"name"`
						Key  string `yaml:"key"`
					} `yaml:"credentials"`
				} `yaml:"authorization"`
			} `yaml:"endpoints"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(raw), &sm); err != nil {
		t.Fatalf("servicemonitor.yaml: %v", err)
	}
	if sm.Kind != "ServiceMonitor" {
		t.Fatalf("kind = %q, want ServiceMonitor", sm.Kind)
	}
	if sm.Metadata.Namespace != svc.Metadata.Namespace {
		t.Fatalf("ServiceMonitor namespace = %q, want the Service namespace %q", sm.Metadata.Namespace, svc.Metadata.Namespace)
	}
	for name, value := range sm.Spec.Selector.MatchLabels {
		if svc.Metadata.Labels[name] != value {
			t.Fatalf("ServiceMonitor selector %s=%q does not match Service labels", name, value)
		}
	}
	if len(sm.Spec.Endpoints) != 1 {
		t.Fatalf("endpoints = %v, want one", sm.Spec.Endpoints)
	}
	endpoint := sm.Spec.Endpoints[0]
	portFound := false
	for _, port := range svc.Spec.Ports {
		if port.Name == endpoint.Port {
			portFound = true
		}
	}
	if !portFound {
		t.Fatalf("ServiceMonitor port = %q, want a Service port name", endpoint.Port)
	}
	if endpoint.Path != "/metrics" {
		t.Fatalf("ServiceMonitor path = %q, want /metrics", endpoint.Path)
	}

	var dep struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						Name string          `yaml:"name"`
						Env  []deploymentEnv `yaml:"env"`
					} `yaml:"containers"`
				} `yaml:"spec"`
			} `yaml:"template"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "deploy/k8s/deployment.yaml")), &dep); err != nil {
		t.Fatalf("deployment.yaml: %v", err)
	}
	var tokenRef struct {
		Name string
		Key  string
	}
	for _, c := range dep.Spec.Template.Spec.Containers {
		if c.Name != "netweather" {
			continue
		}
		for _, e := range c.Env {
			if e.Name == "NETWEATHER_UI_TOKEN" {
				tokenRef.Name = e.ValueFrom.SecretKeyRef.Name
				tokenRef.Key = e.ValueFrom.SecretKeyRef.Key
			}
		}
	}
	if tokenRef.Name == "" {
		t.Fatal("deployment has no NETWEATHER_UI_TOKEN secret reference")
	}
	credentials := endpoint.Authorization.Credentials
	if credentials.Name != tokenRef.Name || credentials.Key != tokenRef.Key {
		t.Fatalf("ServiceMonitor credentials = %s/%s, want %s/%s", credentials.Name, credentials.Key, tokenRef.Name, tokenRef.Key)
	}

	for _, forbidden := range []string{"bearerToken:", "token: ", "password"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("servicemonitor.yaml contains forbidden %q", forbidden)
		}
	}
}

func TestPrometheusRulesCoverDownAndHealthz(t *testing.T) {
	t.Parallel()

	var rule struct {
		Spec struct {
			Groups []struct {
				Rules []struct {
					Alert       string            `yaml:"alert"`
					Expr        string            `yaml:"expr"`
					Labels      map[string]string `yaml:"labels"`
					Annotations map[string]string `yaml:"annotations"`
				} `yaml:"rules"`
			} `yaml:"groups"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "deploy/k8s/monitoring/prometheusrule.yaml")), &rule); err != nil {
		t.Fatalf("prometheusrule.yaml: %v", err)
	}

	wantAlerts := map[string]bool{
		"NetweatherDown":                false,
		"NetweatherHealthzFailing":      false,
		"NetweatherIncidentsOpenRising": false,
	}
	allowedMetrics := map[string]bool{
		"netweather_targets":                        true,
		"netweather_incidents_open":                 true,
		"netweather_targets_class":                  true,
		"netweather_probe_rate_per_second":          true,
		"netweather_blocked_share":                  true,
		"netweather_unmeasurable_targets":           true,
		"netweather_asn_coverage":                   true,
		"netweather_countries":                      true,
		"netweather_top_asn_share":                  true,
		"netweather_top_asn":                        true,
		"up":                                        true,
		"kube_deployment_status_replicas_available": true,
	}
	ignoredTokens := map[string]bool{
		"absent":     true,
		"delta":      true,
		"job":        true,
		"namespace":  true,
		"deployment": true,
		"or":         true,
		"and":        true,
		"unless":     true,
	}
	quoted := regexp.MustCompile(`"[^"]*"`)
	ranges := regexp.MustCompile(`\[[^\]]*\]`)
	tokens := regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

	for _, group := range rule.Spec.Groups {
		for _, r := range group.Rules {
			if _, ok := wantAlerts[r.Alert]; !ok {
				continue
			}
			wantAlerts[r.Alert] = true
			if r.Annotations["summary"] == "" {
				t.Errorf("%s has no summary annotation", r.Alert)
			}
			if r.Annotations["description"] == "" {
				t.Errorf("%s has no description annotation", r.Alert)
			}
			if r.Labels["severity"] == "" {
				t.Errorf("%s has no severity label", r.Alert)
			}
			expr := ranges.ReplaceAllString(quoted.ReplaceAllString(r.Expr, ""), "")
			for _, token := range tokens.FindAllString(expr, -1) {
				if ignoredTokens[token] || allowedMetrics[token] {
					continue
				}
				t.Errorf("%s references unknown metric %q", r.Alert, token)
			}
		}
	}
	for name, found := range wantAlerts {
		if !found {
			t.Errorf("missing alert %s", name)
		}
	}
}

func TestUptimeWorkflowIsPublicAndScheduled(t *testing.T) {
	t.Parallel()

	const healthzURL = "https://netweather.westcountytech.com/healthz"
	workflow := readRepoFile(t, ".github/workflows/uptime.yml")
	for _, want := range []string{
		`cron: "*/15 * * * *"`,
		healthzURL,
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("uptime.yml lacks %q", want)
		}
	}
	if !strings.Contains(readRepoFile(t, ".github/workflows/deploy-azure.yml"), healthzURL) {
		t.Errorf("deploy-azure.yml lacks %q", healthzURL)
	}
	for _, forbidden := range []string{"secrets.", "vars.", "uses:"} {
		if strings.Contains(workflow, forbidden) {
			t.Errorf("uptime.yml contains %q", forbidden)
		}
	}
}

func TestArmEnvPreservesKubernetesSettings(t *testing.T) {
	t.Parallel()

	var dep struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						Name string          `yaml:"name"`
						Env  []deploymentEnv `yaml:"env"`
					} `yaml:"containers"`
				} `yaml:"spec"`
			} `yaml:"template"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "deploy/k8s/deployment.yaml")), &dep); err != nil {
		t.Fatalf("deployment.yaml: %v", err)
	}
	var env map[string]deploymentEnv
	for _, c := range dep.Spec.Template.Spec.Containers {
		if c.Name != "netweather" {
			continue
		}
		env = make(map[string]deploymentEnv, len(c.Env))
		for _, e := range c.Env {
			env[e.Name] = e
		}
	}
	if len(env) == 0 {
		t.Fatal("netweather container not found")
	}

	got := map[string]string{}
	for _, line := range strings.Split(readRepoFile(t, "deploy/arm/.env.example"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("env example line %q has no value", line)
		}
		got[key] = val
	}
	for name, spec := range env {
		val, ok := got[name]
		if !ok {
			t.Errorf("arm env example is missing %s", name)
			continue
		}
		if spec.ValueFrom.SecretKeyRef.Name != "" {
			if val != "" {
				t.Errorf("%s = %q in the example; secret values stay empty", name, val)
			}
			continue
		}
		if val != spec.Value {
			t.Errorf("%s = %q, want the deployment value %q", name, val, spec.Value)
		}
	}
	raw := readRepoFile(t, "deploy/arm/.env.example")
	for _, name := range []string{"NETWEATHER_DAILY_MB", "NETWEATHER_TOR_DAILY_MB"} {
		if got[name] != "COPY_FROM_LIVE" {
			t.Errorf("%s = %q, want an explicit COPY_FROM_LIVE assignment", name, got[name])
		}
	}
	if !strings.Contains(raw, "Copy both values from the live deployment") {
		t.Error("env example does not say the budget values come from the live deployment")
	}
	if got["NETWEATHER_METRICS"] != "true" {
		t.Fatalf("NETWEATHER_METRICS = %q, want true", got["NETWEATHER_METRICS"])
	}
}

func TestMigrationRunbookUsesLiveEnvAndRealRSS(t *testing.T) {
	t.Parallel()

	doc := readRepoFile(t, "docs/MIGRATION_ARM.md")
	for _, want := range []string{
		"k3s kubectl --kubeconfig /etc/rancher/k3s/k3s.yaml -n netweather",
		"get deploy netweather -o jsonpath",
		"envFrom",
		"measure-rss.sh",
		"NETWEATHER_DAILY_MB=6144",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("runbook missing %q", want)
		}
	}
	if strings.Contains(doc, "binary defaults stay in force") {
		t.Error("runbook still says the binary defaults stay in force")
	}
	if strings.Contains(doc, "base64 -d") {
		t.Error("runbook prints a secret by decoding it to the terminal")
	}
}

func TestExportLiveEnvHidesSecretsAndCompareChecksValues(t *testing.T) {
	t.Parallel()

	root := filepath.Join("..", "..", "deploy", "arm")
	dir := t.TempDir()
	fake := filepath.Join(dir, "kubectl")
	if err := os.WriteFile(fake, []byte(`#!/bin/bash
set -euo pipefail
joined="$*"
if [[ "$joined" == *'containers[0].env[*]'* ]]; then
  printf '%b\n' 'NETWEATHER_DAILY_MB\t6144\t\t\t\t\t'
  printf '%b\n' 'NETWEATHER_FEEDS\t\t\t\t\t\t'
  printf '%b\n' 'NETWEATHER_UI_TOKEN\t\tnetweather-auth\ttoken\tfalse\t\t'
  printf '%b\n' 'NETWEATHER_ATLAS_KEY\t\tmissing-secrets\tatlas-key\ttrue\t\t'
  exit 0
fi
if [[ "$joined" == *'envFrom[*]'* ]]; then
  printf '%b\n' 'live-settings\t'
  printf '%b\n' '\tlive-secrets'
  exit 0
fi
if [[ "$joined" == *'get configmap live-settings'* ]]; then
  printf '%b\n' 'NETWEATHER_METRICS\ttrue'
  exit 0
fi
if [[ "$joined" == *'get secret live-secrets'* && "$joined" == *'range'* ]]; then
  printf 'NETWEATHER_RADAR_TOKEN\n'
  exit 0
fi
if [[ "$joined" == *'get secret netweather-auth'* ]]; then
  printf '%s' "$(printf '%s' 'super-secret-token-value' | base64 -w 0)"
  exit 0
fi
if [[ "$joined" == *'get secret live-secrets'* ]]; then
  printf '%s' "$(printf '%s' 'radar-secret-value' | base64 -w 0)"
  exit 0
fi
if [[ "$joined" == *'get secret missing-secrets'* ]]; then
  echo "not found" >&2
  exit 1
fi
echo "unexpected kubectl: $joined" >&2
exit 1
`), 0o755); err != nil {
		t.Fatal(err)
	}

	private := filepath.Join(dir, "live.env")
	public := filepath.Join(dir, "public.txt")
	cmd := exec.Command(filepath.Join(root, "export-live-env.sh"), private, public)
	cmd.Env = append(os.Environ(), "KUBECTL="+fake, "KUBECONFIG="+filepath.Join(dir, "unused"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("export: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "super-secret-token-value") || strings.Contains(string(out), "radar-secret-value") {
		t.Fatalf("export printed a secret:\n%s", out)
	}
	priv := readFile(t, private)
	pub := readFile(t, public)
	if strings.Contains(pub, "super-secret-token-value") || strings.Contains(pub, "radar-secret-value") {
		t.Fatalf("public report contains a secret:\n%s", pub)
	}
	for _, want := range []string{"NETWEATHER_DAILY_MB=6144", "NETWEATHER_FEEDS=", "NETWEATHER_METRICS=true", "NETWEATHER_UI_TOKEN=super-secret-token-value", "NETWEATHER_RADAR_TOKEN=radar-secret-value"} {
		if !strings.Contains(priv, want) {
			t.Errorf("private env missing %q\n%s", want, priv)
		}
	}
	if strings.Contains(priv, "NETWEATHER_ATLAS_KEY=") {
		t.Errorf("absent optional secret was written into the private env:\n%s", priv)
	}
	if !strings.Contains(pub, "literal\tNETWEATHER_DAILY_MB\t6144") || !strings.Contains(pub, "absent\tNETWEATHER_ATLAS_KEY") {
		t.Fatalf("public report = %s", pub)
	}

	host := filepath.Join(dir, "host.env")
	if err := os.WriteFile(host, []byte(priv+"NETWEATHER_IMAGE=ghcr.io/greg-2600/netweather@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmp := exec.Command(filepath.Join(root, "compare-live-env.sh"), public, host)
	if out, err := cmp.CombinedOutput(); err != nil {
		t.Fatalf("compare matching env: %v\n%s", err, out)
	}

	bad := filepath.Join(dir, "bad.env")
	if err := os.WriteFile(bad, []byte(strings.Replace(priv, "NETWEATHER_DAILY_MB=6144", "NETWEATHER_DAILY_MB=2048", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	badCmp := exec.Command(filepath.Join(root, "compare-live-env.sh"), public, bad)
	out, err = badCmp.CombinedOutput()
	if err == nil {
		t.Fatal("compare accepted the binary default over the live budget")
	}
	if !strings.Contains(string(out), "NETWEATHER_DAILY_MB") {
		t.Fatalf("compare output = %s", out)
	}
	if strings.Contains(string(out), "super-secret-token-value") {
		t.Fatalf("compare printed a secret:\n%s", out)
	}

	db := filepath.Join(dir, "netweather.db")
	if err := os.WriteFile(db, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(db, 50<<20); err != nil {
		t.Fatal(err)
	}
	status := filepath.Join(dir, "status")
	if err := os.WriteFile(status, []byte("VmRSS:\t35000 kB\nRssAnon:\t16000 kB\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	measure := exec.Command(filepath.Join(root, "measure-rss.sh"), "1", db)
	measure.Env = append(os.Environ(), "PROC_STATUS="+status)
	if out, err := measure.CombinedOutput(); err != nil {
		t.Fatalf("measure within limit: %v\n%s", err, out)
	}
	over := filepath.Join(dir, "over")
	if err := os.WriteFile(over, []byte("VmRSS:\t700000 kB\nRssAnon:\t16000 kB\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	measure = exec.Command(filepath.Join(root, "measure-rss.sh"), "1", db)
	measure.Env = append(os.Environ(), "PROC_STATUS="+over)
	if err := measure.Run(); err == nil {
		t.Fatal("measure accepted RSS over the 600 MB gate")
	}
	// The gate is configurable, so a tight budget rejects the same process.
	measure = exec.Command(filepath.Join(root, "measure-rss.sh"), "1", db)
	measure.Env = append(os.Environ(), "PROC_STATUS="+status, "RSS_LIMIT_MB=20")
	if err := measure.Run(); err == nil {
		t.Fatal("measure ignored RSS_LIMIT_MB")
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestArmComposeFitsTheSmallHost(t *testing.T) {
	t.Parallel()

	var compose struct {
		Services map[string]struct {
			Image       string `yaml:"image"`
			MemLimit    string `yaml:"mem_limit"`
			MemSwap     string `yaml:"memswap_limit"`
			NetworkMode string `yaml:"network_mode"`
			EnvFile     any    `yaml:"env_file"`
			Ports       []any  `yaml:"ports"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "deploy/arm/docker-compose.yml")), &compose); err != nil {
		t.Fatalf("docker-compose.yml: %v", err)
	}
	if _, ok := compose.Services["caddy"]; ok {
		t.Fatal("arm compose has a caddy service; the Caddy edge lives on the main VM")
	}
	for _, name := range []string{"netweather", "tor"} {
		svc, ok := compose.Services[name]
		if !ok {
			t.Fatalf("missing service %s", name)
		}
		if svc.MemLimit == "" {
			t.Errorf("%s has no mem_limit", name)
		}
		if strings.Contains(strings.ToLower(svc.Image), "postgres") {
			t.Errorf("%s uses postgres; the application stores SQLite", name)
		}
	}
	if got := compose.Services["netweather"].MemLimit; got != "640m" {
		t.Errorf("netweather mem_limit = %q, want 640m", got)
	}
	if got := compose.Services["netweather"].MemSwap; got != "1280m" {
		t.Errorf("netweather memswap_limit = %q, want 1280m", got)
	}
	if got := compose.Services["tor"].MemLimit; got != "128m" {
		t.Errorf("tor mem_limit = %q, want 128m", got)
	}
	if got := compose.Services["tor"].MemSwap; got != "256m" {
		t.Errorf("tor memswap_limit = %q, want 256m", got)
	}
	if compose.Services["tor"].NetworkMode != "service:netweather" {
		t.Fatalf("tor network_mode = %q, want the pod-style shared namespace", compose.Services["tor"].NetworkMode)
	}
	if compose.Services["netweather"].EnvFile == nil {
		t.Fatal("netweather does not read the host env file")
	}

	wantPorts := map[string]bool{
		"127.0.0.1:2600:2600":                              false,
		"${NETWEATHER_PRIVATE_BIND:-10.240.1.5}:2600:2600": false,
	}
	for _, port := range compose.Services["netweather"].Ports {
		got := fmt.Sprint(port)
		if _, ok := wantPorts[got]; ok {
			wantPorts[got] = true
			continue
		}
		t.Errorf("unexpected netweather port %q", got)
	}
	for port, found := range wantPorts {
		if !found {
			t.Errorf("netweather does not publish %q", port)
		}
	}
	for _, port := range compose.Services["netweather"].Ports {
		if strings.Contains(fmt.Sprint(port), "0.0.0.0:2600") {
			t.Fatalf("app publishes 2600 on all interfaces: %v", port)
		}
	}
}

func TestAzureLoginPinIsTheReviewedTag(t *testing.T) {
	t.Parallel()

	const pin = "a641126d1b8aa4d1fa005f4f92df94a3a4c4c906"
	raw := readRepoFile(t, ".github/workflows/deploy-azure.yml")
	if !strings.Contains(raw, "azure/login@"+pin+" # v3.1.0") {
		t.Fatalf("deploy-azure.yml does not pin azure/login to %s (# v3.1.0)", pin)
	}
	if strings.Contains(raw, "a641126d1b8aa4d1fa005f4f92df94c3a4c4c906") {
		t.Fatal("deploy-azure.yml still has the mistyped azure/login pin")
	}
}

func TestAzureDeploySelectsK3sOrArm(t *testing.T) {
	t.Parallel()

	raw := readRepoFile(t, ".github/workflows/deploy-azure.yml")
	for _, want := range []string{
		"environment: azure-production",
		"vars.DEPLOY_TARGET || 'azure-k3s'",
		"azure-k3s",
		"azure-arm",
		"AZURE_ARM_VM_NAME",
		"deploy/arm/deploy.sh",
		"https://netweather.westcountytech.com/healthz",
		"contents: read",
		"id-token: write",
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("deploy-azure.yml lacks %q", want)
		}
	}
	if strings.Contains(raw, "secrets.") {
		t.Error("deploy-azure.yml reads a GitHub secret; OIDC uses repository variables")
	}
	if strings.Contains(raw, "caddy") || strings.Contains(raw, "CADDY") {
		t.Error("deploy-azure.yml still ships a Caddy artifact; TLS terminates on the main VM")
	}
	if strings.Count(raw, "az vm run-command invoke") != 2 {
		t.Fatalf("run-command invocations = %d, want one per target", strings.Count(raw, "az vm run-command invoke"))
	}
	remote := readRepoFile(t, "deploy/arm/deploy.sh")
	for _, want := range []string{"rollback", "prune_repo", "pre-migration", "/healthz", "deploy: OK"} {
		if !strings.Contains(remote, want) {
			t.Errorf("deploy.sh lacks %q", want)
		}
	}
	if strings.Contains(remote, "Caddyfile") || strings.Contains(remote, "CADDY_B64") {
		t.Error("deploy.sh still writes or reads Caddy artifacts")
	}
	bootstrap := readRepoFile(t, "deploy/arm/bootstrap.sh")
	for _, want := range []string{"1024", "2048", "ufw allow from", "port 2600"} {
		if !strings.Contains(bootstrap, want) {
			t.Errorf("bootstrap.sh lacks %q", want)
		}
	}
	if strings.Contains(bootstrap, "az vm delete") || strings.Contains(bootstrap, "public-ip") {
		t.Error("bootstrap must not move the public IP or delete a VM")
	}
}
