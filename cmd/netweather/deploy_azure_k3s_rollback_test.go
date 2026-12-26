package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	oldNetweatherImage = "ghcr.io/greg-2600/netweather:1.0.0"
	oldTorImage        = "ghcr.io/greg-2600/netweather-tor:1.0.0"
)

const fakeSudoKubectl = `#!/usr/bin/env bash
state="${FAKE_STATE_DIR:?}"
printf '%s\n' "$*" >> "$state/kubectl_calls"

if [ "${1:-}" != "k3s" ] || [ "${2:-}" != "kubectl" ]; then
  echo "fake sudo: expected k3s kubectl, got: $*" >&2
  exit 1
fi
shift 2
if [ "${1:-}" = "-n" ] && [ "${2:-}" = "netweather" ]; then
  shift 2
fi

cmd="${1:-}"
shift || true
case "$cmd" in
  get)
    jsonpath=""
    while [ "$#" -gt 0 ]; do
      case "$1" in
        jsonpath=*) jsonpath="${1#jsonpath=}" ;;
      esac
      shift
    done
    if [[ "$jsonpath" == *revision* ]]; then
      cat "$state/revision"
    elif [[ "$jsonpath" == *'name=="netweather"'* ]]; then
      cat "$state/netweather"
    elif [[ "$jsonpath" == *'name=="tor"'* ]]; then
      cat "$state/tor"
    else
      echo "fake sudo: unknown jsonpath: $jsonpath" >&2
      exit 1
    fi
    ;;
  set)
    if [ "${1:-}" != "image" ] || [ "${2:-}" != "deployment/netweather" ]; then
      echo "fake sudo: unexpected set args: $*" >&2
      exit 1
    fi
    shift 2
    if [ "${FAKE_SET_IMAGE_FAIL:-0}" = "1" ]; then
      echo "fake sudo: set image failed" >&2
      exit 1
    fi
    new_nw=""
    new_tor=""
    while [ "$#" -gt 0 ]; do
      case "$1" in
        netweather=*) new_nw="${1#netweather=}" ;;
        tor=*) new_tor="${1#tor=}" ;;
      esac
      shift
    done
    if [ -z "$new_nw" ] || [ -z "$new_tor" ]; then
      echo "fake sudo: missing image assignment" >&2
      exit 1
    fi
    cur_nw="$(cat "$state/netweather")"
    cur_tor="$(cat "$state/tor")"
    if [ "$new_nw" != "$cur_nw" ] || [ "$new_tor" != "$cur_tor" ]; then
      rev="$(cat "$state/revision")"
      printf '%s\n' "$cur_nw" > "$state/rev_${rev}_netweather"
      printf '%s\n' "$cur_tor" > "$state/rev_${rev}_tor"
      rev=$((rev + 1))
      printf '%s\n' "$rev" > "$state/revision"
    fi
    printf '%s\n' "$new_nw" > "$state/netweather"
    printf '%s\n' "$new_tor" > "$state/tor"
    ;;
  rollout)
    sub="${1:-}"
    shift || true
    case "$sub" in
      status)
        count=0
        if [ -f "$state/rollout_calls" ]; then
          count="$(cat "$state/rollout_calls")"
        fi
        count=$((count + 1))
        printf '%s\n' "$count" > "$state/rollout_calls"
        limit="${FAKE_ROLLOUT_FAIL_COUNT:-0}"
        if [ "$count" -le "$limit" ]; then
          echo "fake sudo: rollout status not ready" >&2
          exit 1
        fi
        ;;
      undo)
        if [ "${FAKE_UNDO_FAIL:-0}" = "1" ]; then
          echo "fake sudo: undo failed" >&2
          exit 1
        fi
        target=""
        while [ "$#" -gt 0 ]; do
          case "$1" in
            --to-revision=*) target="${1#--to-revision=}" ;;
          esac
          shift
        done
        if [ -z "$target" ] || [ ! -f "$state/rev_${target}_netweather" ]; then
          echo "fake sudo: no such revision: ${target}" >&2
          exit 1
        fi
        cp "$state/rev_${target}_netweather" "$state/netweather"
        cp "$state/rev_${target}_tor" "$state/tor"
        ;;
      *)
        echo "fake sudo: unknown rollout subcommand: ${sub}" >&2
        exit 1
        ;;
    esac
    ;;
  *)
    echo "fake sudo: unknown kubectl command: ${cmd}" >&2
    exit 1
    ;;
esac
`

const fakeCurl = `#!/usr/bin/env bash
state="${FAKE_STATE_DIR:?}"
printf '%s\n' "$*" >> "$state/curl_calls"
count=0
if [ -f "$state/curl_calls_count" ]; then
  count="$(cat "$state/curl_calls_count")"
fi
count=$((count + 1))
printf '%s\n' "$count" > "$state/curl_calls_count"
fail_count="${FAKE_CURL_FAIL_COUNT:-0}"
if [ "$count" -le "$fail_count" ]; then
  echo "fake curl: healthz failed" >&2
  exit 1
fi
if [ "${FAKE_CURL_BAD_STATUS:-0}" = "1" ]; then
  printf '%s' '{"status":"down"}'
  exit 0
fi
printf '%s' '{"status":"ok"}'
`

type k3sResult struct {
	output   string
	exitCode int
	state    string
}

func (r k3sResult) readState(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(r.state, name))
	if err != nil {
		t.Fatalf("read state %s: %v", name, err)
	}
	return strings.TrimSpace(string(body))
}

func (r k3sResult) stateExists(name string) bool {
	_, err := os.Stat(filepath.Join(r.state, name))
	return err == nil
}

type k3sHarness struct {
	bash   string
	script string
}

func newK3sHarness(t *testing.T) *k3sHarness {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("deploy_azure_k3s.sh is exercised on Linux in CI")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available; deploy_azure_k3s.sh is exercised in CI")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "scripts", "deploy_azure_k3s.sh")
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("deploy_azure_k3s.sh: %v", err)
	}
	return &k3sHarness{bash: bash, script: script}
}

func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func seedDefaultState(t *testing.T, state string) {
	t.Helper()
	files := map[string]string{
		"revision":   "1\n",
		"netweather": oldNetweatherImage + "\n",
		"tor":        oldTorImage + "\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(state, name), []byte(content), 0o644); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
}

func (h *k3sHarness) run(t *testing.T, env map[string]string, seed func(state string), args ...string) k3sResult {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	writeExecutable(t, filepath.Join(bin, "sudo"), fakeSudoKubectl)
	writeExecutable(t, filepath.Join(bin, "curl"), fakeCurl)
	seedDefaultState(t, state)
	if seed != nil {
		seed(state)
	}

	envMap := map[string]string{}
	for _, kv := range os.Environ() {
		if key, value, ok := strings.Cut(kv, "="); ok {
			envMap[key] = value
		}
	}
	envMap["PATH"] = bin + string(os.PathListSeparator) + envMap["PATH"]
	// Drop inherited FAKE_* settings so the caller's environment cannot change
	// what the fake sudo and curl do. Each test sets only what it needs.
	for key := range envMap {
		if strings.HasPrefix(key, "FAKE_") {
			delete(envMap, key)
		}
	}
	envMap["FAKE_STATE_DIR"] = state
	envMap["VERSION"] = "1.0.1"
	for key, value := range env {
		envMap[key] = value
	}
	cmdEnv := make([]string, 0, len(envMap))
	for key, value := range envMap {
		cmdEnv = append(cmdEnv, key+"="+value)
	}

	cmd := exec.Command(h.bash, append([]string{h.script}, args...)...)
	cmd.Env = cmdEnv
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run deploy_azure_k3s.sh: %v\n%s", err, out.String())
		}
		code = exitErr.ExitCode()
	}
	return k3sResult{output: out.String(), exitCode: code, state: state}
}

func requireOutput(t *testing.T, output string, wants, forbidden []string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(output, want) {
			t.Errorf("output missing %q:\n%s", want, output)
		}
	}
	for _, bad := range forbidden {
		if strings.Contains(output, bad) {
			t.Errorf("output contains %q:\n%s", bad, output)
		}
	}
}

func TestAzureK3sDeployDryRun(t *testing.T) {
	t.Parallel()

	h := newK3sHarness(t)
	res := h.run(t, nil, nil, "--dry-run")
	if res.exitCode != 0 {
		t.Fatalf("dry run exit code = %d, want 0\n%s", res.exitCode, res.output)
	}
	requireOutput(t, res.output, []string{
		"DRY: record current deployment revision",
		"DRY: set image deployment/netweather",
		"DRY: wait for rollout status",
		"DRY: check https://netweather.westcountytech.com/healthz",
		"DRY: on failure roll back to the recorded revision",
		"DRY: wait for the restored rollout status",
	}, []string{"deploy: OK"})
	if res.stateExists("kubectl_calls") || res.stateExists("curl_calls") {
		t.Errorf("dry run touched kubectl or curl:\n%s", res.output)
	}
	if got := res.readState(t, "revision"); got != "1" {
		t.Errorf("dry run revision = %q, want 1", got)
	}
	if got := res.readState(t, "netweather"); got != oldNetweatherImage {
		t.Errorf("dry run changed netweather image to %q", got)
	}
}

func TestAzureK3sDeployHappyPath(t *testing.T) {
	t.Parallel()

	h := newK3sHarness(t)
	res := h.run(t, nil, nil)
	if res.exitCode != 0 {
		t.Fatalf("deploy exit code = %d, want 0\n%s", res.exitCode, res.output)
	}
	requireOutput(t, res.output, []string{
		"deploy: image 1.0.1 is rolled out",
		"deploy: healthz reports status ok",
		"deploy: OK",
	}, nil)
	if got := res.readState(t, "revision"); got != "2" {
		t.Errorf("revision = %q, want 2", got)
	}
	if got := res.readState(t, "netweather"); got != "ghcr.io/greg-2600/netweather:1.0.1" {
		t.Errorf("netweather image = %q", got)
	}
	if got := res.readState(t, "tor"); got != "ghcr.io/greg-2600/netweather-tor:1.0.1" {
		t.Errorf("tor image = %q", got)
	}
	calls := res.readState(t, "kubectl_calls")
	if strings.Contains(calls, "rollout undo") {
		t.Errorf("happy path called rollout undo:\n%s", calls)
	}
	curlCalls := res.readState(t, "curl_calls")
	for _, want := range []string{
		"-fsS --retry 3 --retry-delay 5 --max-time 15",
		"https://netweather.westcountytech.com/healthz",
	} {
		if !strings.Contains(curlCalls, want) {
			t.Errorf("curl calls missing %q:\n%s", want, curlCalls)
		}
	}
}

func TestAzureK3sDeployRolloutFailureRollsBack(t *testing.T) {
	t.Parallel()

	h := newK3sHarness(t)
	res := h.run(t, map[string]string{"FAKE_ROLLOUT_FAIL_COUNT": "1"}, nil)
	if res.exitCode == 0 {
		t.Fatalf("deploy exit code = 0 after rollout failure\n%s", res.output)
	}
	requireOutput(t, res.output, []string{
		"deploy: rollout did not become ready",
		"deploy: rolling back to revision 1",
		"deploy: rollback restored revision 1",
		"deploy: rollback healthz reports status ok",
	}, []string{"deploy: OK"})
	calls := res.readState(t, "kubectl_calls")
	undo := "k3s kubectl -n netweather rollout undo deployment/netweather --to-revision=1"
	if !strings.Contains(calls, undo) {
		t.Errorf("kubectl calls missing %q:\n%s", undo, calls)
	}
	if got := res.readState(t, "netweather"); got != oldNetweatherImage {
		t.Errorf("netweather image after rollback = %q, want %q", got, oldNetweatherImage)
	}
	if got := res.readState(t, "tor"); got != oldTorImage {
		t.Errorf("tor image after rollback = %q, want %q", got, oldTorImage)
	}
}

func TestAzureK3sDeployHealthzFailureRollsBack(t *testing.T) {
	t.Parallel()

	h := newK3sHarness(t)
	res := h.run(t, map[string]string{"FAKE_CURL_FAIL_COUNT": "1"}, nil)
	if res.exitCode == 0 {
		t.Fatalf("deploy exit code = 0 after healthz failure\n%s", res.output)
	}
	requireOutput(t, res.output, []string{
		"deploy: public healthz did not report status ok",
		"deploy: rollback restored revision 1",
		"deploy: rollback healthz reports status ok",
	}, []string{"deploy: OK"})
	calls := res.readState(t, "kubectl_calls")
	if !strings.Contains(calls, "rollout undo deployment/netweather --to-revision=1") {
		t.Errorf("kubectl calls lack rollout undo:\n%s", calls)
	}
	if got := res.readState(t, "netweather"); got != oldNetweatherImage {
		t.Errorf("netweather image after rollback = %q, want %q", got, oldNetweatherImage)
	}
}

func TestAzureK3sDeployHealthzBadStatusRollsBack(t *testing.T) {
	t.Parallel()

	h := newK3sHarness(t)
	res := h.run(t, map[string]string{"FAKE_CURL_BAD_STATUS": "1"}, nil)
	if res.exitCode == 0 {
		t.Fatalf("deploy exit code = 0 when healthz status is not ok\n%s", res.output)
	}
	requireOutput(t, res.output, []string{
		"deploy: public healthz did not report status ok",
		"deploy: rolling back to revision 1",
		"deploy: rollback restored revision 1 images, but healthz is still not ok",
		"deploy: the previous revision images were restored, but healthz is still not ok; the deploy failed",
	}, []string{"deploy: OK", "deploy: rollback failed"})
	if got := res.readState(t, "netweather"); got != oldNetweatherImage {
		t.Errorf("netweather image after rollback = %q, want %q", got, oldNetweatherImage)
	}
	if got := res.readState(t, "tor"); got != oldTorImage {
		t.Errorf("tor image after rollback = %q, want %q", got, oldTorImage)
	}
}

func TestAzureK3sDeployRollbackUndoFailure(t *testing.T) {
	t.Parallel()

	h := newK3sHarness(t)
	res := h.run(t, map[string]string{
		"FAKE_ROLLOUT_FAIL_COUNT": "1",
		"FAKE_UNDO_FAIL":          "1",
	}, nil)
	if res.exitCode == 0 {
		t.Fatalf("deploy exit code = 0 after undo failure\n%s", res.output)
	}
	requireOutput(t, res.output, []string{
		"deploy: rollback failed: rollout undo failed",
	}, []string{"deploy: OK"})
}

func TestAzureK3sDeployRollbackRolloutNotReady(t *testing.T) {
	t.Parallel()

	h := newK3sHarness(t)
	res := h.run(t, map[string]string{"FAKE_ROLLOUT_FAIL_COUNT": "2"}, nil)
	if res.exitCode == 0 {
		t.Fatalf("deploy exit code = 0 when rollback rollout not ready\n%s", res.output)
	}
	requireOutput(t, res.output, []string{
		"deploy: rollback failed: restored revision did not become ready",
	}, []string{"deploy: OK"})
}

func TestAzureK3sDeployRollbackHealthzFailure(t *testing.T) {
	t.Parallel()

	h := newK3sHarness(t)
	res := h.run(t, map[string]string{
		"FAKE_ROLLOUT_FAIL_COUNT": "1",
		"FAKE_CURL_FAIL_COUNT":    "1",
	}, nil)
	if res.exitCode == 0 {
		t.Fatalf("deploy exit code = 0 when rollback healthz fails\n%s", res.output)
	}
	requireOutput(t, res.output, []string{
		"deploy: rollback restored revision 1 images, but healthz is still not ok",
		"deploy: the previous revision images were restored, but healthz is still not ok; the deploy failed",
	}, []string{"deploy: OK", "deploy: rollback failed"})
}

func TestAzureK3sDeploySetImageFailure(t *testing.T) {
	t.Parallel()

	h := newK3sHarness(t)
	res := h.run(t, map[string]string{"FAKE_SET_IMAGE_FAIL": "1"}, nil)
	if res.exitCode == 0 {
		t.Fatalf("deploy exit code = 0 after set image failure\n%s", res.output)
	}
	requireOutput(t, res.output, []string{
		"deploy: set image failed",
		"deploy: rollback skipped: deployment revision did not change from 1",
	}, []string{"deploy: OK"})
	calls := res.readState(t, "kubectl_calls")
	if strings.Contains(calls, "rollout undo") {
		t.Errorf("set image failure with unchanged revision called rollout undo:\n%s", calls)
	}
	if got := res.readState(t, "revision"); got != "1" {
		t.Errorf("revision = %q, want 1", got)
	}
	if got := res.readState(t, "netweather"); got != oldNetweatherImage {
		t.Errorf("netweather image = %q, want %q", got, oldNetweatherImage)
	}
}

func TestAzureK3sDeploySameVersionFailureDoesNotRollBack(t *testing.T) {
	t.Parallel()

	h := newK3sHarness(t)
	seedSame := func(state string) {
		if err := os.WriteFile(filepath.Join(state, "netweather"),
			[]byte("ghcr.io/greg-2600/netweather:1.0.1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(state, "tor"),
			[]byte("ghcr.io/greg-2600/netweather-tor:1.0.1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res := h.run(t, map[string]string{"FAKE_CURL_FAIL_COUNT": "1"}, seedSame)
	if res.exitCode == 0 {
		t.Fatalf("deploy exit code = 0 after same-version healthz failure\n%s", res.output)
	}
	requireOutput(t, res.output, []string{
		"deploy: 1.0.1 is already running on both containers",
		"deploy: rollback skipped: 1.0.1 was already running",
	}, []string{"deploy: OK"})
	calls := res.readState(t, "kubectl_calls")
	if strings.Contains(calls, "rollout undo") {
		t.Errorf("same-version redeploy called rollout undo:\n%s", calls)
	}
	if got := res.readState(t, "revision"); got != "1" {
		t.Errorf("revision = %q, want 1", got)
	}
}

func TestAzureK3sDeployInvalidVersion(t *testing.T) {
	t.Parallel()

	h := newK3sHarness(t)
	res := h.run(t, map[string]string{"VERSION": "not-a-version"}, nil)
	if res.exitCode == 0 {
		t.Fatalf("deploy exit code = 0 for invalid version\n%s", res.output)
	}
	requireOutput(t, res.output, []string{
		"deploy: VERSION is not a release version",
	}, []string{"deploy: OK"})
	if res.stateExists("kubectl_calls") || res.stateExists("curl_calls") {
		t.Errorf("invalid version touched kubectl or curl:\n%s", res.output)
	}
}

func TestAzureK3sDeployUnknownArgument(t *testing.T) {
	t.Parallel()

	h := newK3sHarness(t)
	res := h.run(t, nil, nil, "--bogus")
	if res.exitCode != 2 {
		t.Fatalf("unknown argument exit code = %d, want 2\n%s", res.exitCode, res.output)
	}
	requireOutput(t, res.output, []string{
		"deploy: unknown argument: --bogus",
	}, []string{"deploy: OK"})
	if res.stateExists("kubectl_calls") || res.stateExists("curl_calls") {
		t.Errorf("unknown argument touched kubectl or curl:\n%s", res.output)
	}
}

func TestAzureK3sDeployWorkflowUsesRollbackScript(t *testing.T) {
	t.Parallel()

	raw := readRepoFile(t, ".github/workflows/deploy-azure.yml")
	for _, want := range []string{
		"workflow_dispatch:",
		"workflow_run:",
		`workflows: ["release"]`,
		"types: [completed]",
		"environment: azure-production",
		"group: deploy-azure-production",
		`printf 'export VERSION=%q\n' "$VERSION"`,
		"cat scripts/deploy_azure_k3s.sh",
		"https://netweather.westcountytech.com/healthz",
		"deploy: OK",
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("deploy-azure.yml lacks %q", want)
		}
	}
	for _, forbidden := range []string{"secrets.", "terraform apply"} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("deploy-azure.yml contains %q", forbidden)
		}
	}

	script := readRepoFile(t, "scripts/deploy_azure_k3s.sh")
	for _, want := range []string{
		"rollout undo",
		"--to-revision=",
		"--dry-run",
		"deploy: rollback failed",
		"deploy: OK",
		"https://netweather.westcountytech.com/healthz",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("deploy_azure_k3s.sh lacks %q", want)
		}
	}
}
