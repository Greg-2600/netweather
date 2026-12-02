package logo

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// DefaultRefresh is the successful-fetch interval. The failure interval is
// fixed at seven days so a site that blocks the monitor is asked once a week at
// most.
const (
	DefaultRefresh = 30 * 24 * time.Hour
	FailureRefresh = 7 * 24 * time.Hour
	MinRefreshDays = 7
	MaxRefreshDays = 90
)

// Config is the runtime switch and refresh interval read from the
// environment.
type Config struct {
	Enabled bool
	Refresh time.Duration
}

// ConfigFromEnv reads NETWEATHER_LOGOS (default true) and
// NETWEATHER_LOGO_REFRESH_DAYS (default 30, clamped to 7 through 90). A
// malformed value is a startup error rather than a silent default, because
// this setting controls an outbound request.
func ConfigFromEnv() (Config, error) {
	cfg := Config{Enabled: true, Refresh: DefaultRefresh}

	if raw := strings.TrimSpace(os.Getenv("NETWEATHER_LOGOS")); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("NETWEATHER_LOGOS %q is not a boolean", raw)
		}
		cfg.Enabled = enabled
	}

	if raw := strings.TrimSpace(os.Getenv("NETWEATHER_LOGO_REFRESH_DAYS")); raw != "" {
		days, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("NETWEATHER_LOGO_REFRESH_DAYS %q is not an integer", raw)
		}
		switch {
		case days < MinRefreshDays:
			days = MinRefreshDays
		case days > MaxRefreshDays:
			days = MaxRefreshDays
		}
		cfg.Refresh = time.Duration(days) * 24 * time.Hour
	}
	return cfg, nil
}
