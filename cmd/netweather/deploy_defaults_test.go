package main

import (
	"os"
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
