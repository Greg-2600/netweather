package api_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Greg-2600/netweather/internal/api"
)

func TestConfigFromEnvValidationErrorsNameSettingWithoutSecrets(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	missing := filepath.Join(dir, "missing-token")
	empty := filepath.Join(dir, "empty-token")
	if err := os.WriteFile(empty, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shortFile := filepath.Join(dir, "short-token")
	shortFileToken := "short-file-tok"
	if err := os.WriteFile(shortFile, []byte(shortFileToken), 0o600); err != nil {
		t.Fatal(err)
	}
	tokenDir := filepath.Join(dir, "token-dir")
	if err := os.Mkdir(tokenDir, 0o700); err != nil {
		t.Fatal(err)
	}
	secretToken := "0123456789abcdef-secret"
	groupReadable := filepath.Join(dir, "group-readable-token")
	if err := os.WriteFile(groupReadable, []byte(secretToken), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(groupReadable, 0o640); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name        string
		env         map[string]string
		want        []string
		notWant     []string
		skipWindows bool
	}{
		{
			name: "invalid listen address",
			env:  map[string]string{"NETWEATHER_UI_LISTEN": "not-an-address"},
			want: []string{"NETWEATHER_UI_LISTEN", "not-an-address"},
		},
		{
			name: "listen port out of range",
			env: map[string]string{
				"NETWEATHER_UI_LISTEN":       "127.0.0.1:70000",
				"NETWEATHER_UI_ALLOW_PUBLIC": "true",
			},
			want: []string{"NETWEATHER_UI_LISTEN", "70000", "0-65535"},
		},
		{
			name: "listen port is not a number",
			env: map[string]string{
				"NETWEATHER_UI_LISTEN":       "127.0.0.1:http",
				"NETWEATHER_UI_ALLOW_PUBLIC": "true",
			},
			want: []string{"NETWEATHER_UI_LISTEN", "http", "0-65535"},
		},
		{
			name: "invalid allow public",
			env:  map[string]string{"NETWEATHER_UI_ALLOW_PUBLIC": "maybe"},
			want: []string{"NETWEATHER_UI_ALLOW_PUBLIC", "boolean", "maybe"},
		},
		{
			name:    "short inline token",
			env:     map[string]string{"NETWEATHER_UI_TOKEN": "short-secret"},
			want:    []string{"NETWEATHER_UI_TOKEN", "NETWEATHER_UI_TOKEN_FILE", "minimum"},
			notWant: []string{"short-secret"},
		},
		{
			name:    "short token file",
			env:     map[string]string{"NETWEATHER_UI_TOKEN_FILE": shortFile},
			want:    []string{"NETWEATHER_UI_TOKEN", "NETWEATHER_UI_TOKEN_FILE", "minimum"},
			notWant: []string{shortFileToken},
		},
		{
			name: "missing token file",
			env:  map[string]string{"NETWEATHER_UI_TOKEN_FILE": missing},
			want: []string{"NETWEATHER_UI_TOKEN_FILE", missing},
		},
		{
			name: "empty token file",
			env:  map[string]string{"NETWEATHER_UI_TOKEN_FILE": empty},
			want: []string{"NETWEATHER_UI_TOKEN_FILE", "empty"},
		},
		{
			name: "unreadable token file",
			env:  map[string]string{"NETWEATHER_UI_TOKEN_FILE": tokenDir},
			want: []string{"NETWEATHER_UI_TOKEN_FILE", tokenDir},
		},
		{
			name:        "group readable token file",
			env:         map[string]string{"NETWEATHER_UI_TOKEN_FILE": groupReadable},
			want:        []string{"NETWEATHER_UI_TOKEN_FILE", "group/world readable", "chmod 600"},
			notWant:     []string{secretToken},
			skipWindows: true,
		},
		{
			name: "public bind without token",
			env:  map[string]string{"NETWEATHER_UI_LISTEN": "0.0.0.0:2600"},
			want: []string{
				"NETWEATHER_UI_LISTEN",
				"without auth",
				"NETWEATHER_UI_TOKEN_FILE",
				"NETWEATHER_UI_TOKEN",
				"NETWEATHER_UI_ALLOW_PUBLIC",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.skipWindows && runtime.GOOS == "windows" {
				t.Skip("Windows has no POSIX modes")
			}

			_, err := api.FromEnv(env(tc.env))
			if err == nil {
				t.Fatalf("FromEnv(%v) = nil error, want an error", tc.env)
			}
			msg := err.Error()
			for _, want := range tc.want {
				if !strings.Contains(msg, want) {
					t.Errorf("error = %q, want substring %q", msg, want)
				}
			}
			for _, forbidden := range tc.notWant {
				if strings.Contains(msg, forbidden) {
					t.Errorf("error = %q echoed %q", msg, forbidden)
				}
			}

			_, again := api.FromEnv(env(tc.env))
			if again == nil {
				t.Fatal("second FromEnv call returned nil error")
			}
			if again.Error() != msg {
				t.Errorf("error is not deterministic: %q then %q", msg, again.Error())
			}
		})
	}
}

func TestConfigValidateErrorsNameSettingWithoutSecrets(t *testing.T) {
	t.Parallel()

	shortToken := "short-secret"
	cases := []struct {
		name    string
		cfg     api.Config
		want    []string
		notWant []string
	}{
		{
			name: "bad listen address",
			cfg:  api.Config{Listen: "not-an-address"},
			want: []string{"NETWEATHER_UI_LISTEN", "not-an-address"},
		},
		{
			name: "bad listen port",
			cfg:  api.Config{Listen: "127.0.0.1:70000"},
			want: []string{"NETWEATHER_UI_LISTEN", "70000", "0-65535"},
		},
		{
			name:    "short token",
			cfg:     api.Config{Listen: "127.0.0.1:2600", Token: shortToken},
			want:    []string{"NETWEATHER_UI_TOKEN", "NETWEATHER_UI_TOKEN_FILE", "minimum"},
			notWant: []string{shortToken},
		},
		{
			name: "public bind without auth",
			cfg:  api.Config{Listen: "0.0.0.0:2600"},
			want: []string{
				"NETWEATHER_UI_LISTEN",
				"without auth",
				"NETWEATHER_UI_TOKEN_FILE",
				"NETWEATHER_UI_TOKEN",
				"NETWEATHER_UI_ALLOW_PUBLIC",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if err == nil {
				t.Fatal("Validate() = nil, want an error")
			}
			msg := err.Error()
			for _, want := range tc.want {
				if !strings.Contains(msg, want) {
					t.Errorf("error = %q, want substring %q", msg, want)
				}
			}
			for _, forbidden := range tc.notWant {
				if strings.Contains(msg, forbidden) {
					t.Errorf("error = %q echoed %q", msg, forbidden)
				}
			}
			if again := tc.cfg.Validate(); again == nil || again.Error() != msg {
				t.Errorf("Validate is not deterministic: first %q, second %v", msg, again)
			}
		})
	}
}
