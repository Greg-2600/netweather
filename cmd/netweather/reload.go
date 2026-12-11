package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/Greg-2600/netweather/internal/agent"
	"github.com/Greg-2600/netweather/internal/config"
	"github.com/Greg-2600/netweather/internal/store"
)

// reloadWork is the live scheduler state a reload must update. A zero value
// keeps the old local-only behaviour for tests that do not build Tor agents.
type reloadWork struct {
	live      []string
	torAgents []*agent.Agent
	torSpecs  []torSpec
}

// reloadTargets reconciles the config file into the store and the local agent.
// Targets removed from the file are disabled, never deleted; history survives
// edits. It keeps the pre-skip_vantages signature for the local-only tests.
func reloadTargets(ctx context.Context, st *store.Store, ag *agent.Agent, lg *slog.Logger) error {
	return reloadTargetsWith(ctx, st, ag, lg, reloadWork{})
}

// reloadTargetsWith applies the same work-list omission as startup. The local
// agent gets every target that does not skip "local"; each Tor agent gets the
// same selection it had at startup, recomputed before the slot cap so a new
// skip frees a slot for another host.
func reloadTargetsWith(ctx context.Context, st *store.Store, ag *agent.Agent, lg *slog.Logger, work reloadWork) error {
	targets, err := loadTargetsWithLive(ctx, st, work.live)
	if err != nil {
		return err
	}
	if err := retireRemovedTargets(ctx, st, targets, lg); err != nil {
		return err
	}

	ag.SetTargets(selectLocalTargets(targets))

	if len(work.torAgents) > 0 {
		maxTargets, _, err := torLimits()
		if err != nil {
			return err
		}
		for i, spec := range work.torSpecs {
			if i >= len(work.torAgents) {
				break
			}
			blind := torUnmeasurable(ctx, st, lg, spec.ID)
			work.torAgents[i].SetTargets(selectTorTargets(targets, maxTargets, spec.ID, blind))
		}
	}
	return nil
}

// retireRemovedTargets disables store targets that are no longer in the loaded
// config. It runs on both startup and reload. A nil target set means no config
// file was loaded (NETWEATHER_SEED=none), so nothing is retired and history is
// left untouched. An empty target set is also a no-op: a config file that loads
// zero targets must never disable the whole fleet.
func retireRemovedTargets(ctx context.Context, st *store.Store, targets []agent.Target, lg *slog.Logger) error {
	if len(targets) == 0 {
		return nil
	}

	live := make(map[string]struct{}, len(targets))
	for _, t := range targets {
		live[t.ID] = struct{}{}
	}

	current, err := st.TargetIDs(ctx)
	if err != nil {
		return err
	}
	for _, id := range current {
		if _, ok := live[id]; ok {
			continue
		}
		if err := st.DisableTarget(ctx, id); err != nil {
			return err
		}
		lg.Info("target disabled by config",
			"event", "target_disabled", "component", "config", "target_id", id)
	}
	return nil
}

// configStamp is the change signal for a config path. A file's mtime and size
// are enough. A directory needs a walk: editing sites/financial/banking.txt does
// not change the directory's own mtime, so a stat on the root would miss the
// edit that matters.
func configStamp(path string) (string, error) {
	info, err := os.Stat(path) // #nosec G703 -- operator-supplied NETWEATHER_CONFIG.
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return fmt.Sprintf("%d|%d", info.ModTime().UnixNano(), info.Size()), nil
	}

	var (
		newest int64
		total  int64
		count  int
	)
	err = filepath.WalkDir(path, func(p string, entry os.DirEntry, err error) error { // #nosec G703 -- operator-supplied NETWEATHER_CONFIG.
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		fi, err := entry.Info()
		if err != nil {
			return err
		}
		if mt := fi.ModTime().UnixNano(); mt > newest {
			newest = mt
		}
		total += fi.Size()
		count++
		return nil
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d|%d|%d", newest, total, count), nil
}

// configLoop polls the target file or directory and reloads on change. Polling
// rather than a filesystem watcher because config edits are rare, the check is
// one walk, and inotify does not follow into every bind mount.
//
// reload records the outcome so a rejected edit is shown on the board, not only
// written to the log (THREAT_MODEL.md T36). The previous target set stays live
// either way.
func configLoop(ctx context.Context, st *store.Store, ag *agent.Agent, lg *slog.Logger, reload *config.ReloadState, work reloadWork) {
	path := os.Getenv("NETWEATHER_CONFIG")
	if path == "" {
		return
	}

	last, _ := configStamp(path)

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			stamp, err := configStamp(path)
			if err != nil {
				continue
			}
			if stamp == last {
				continue
			}
			last = stamp

			if err := reloadTargetsWith(ctx, st, ag, lg, work); err != nil {
				// The old target set stays live: a typo must not stop monitoring.
				lg.Warn("config reload rejected; previous targets stay live",
					"event", "config_reload_failed", "component", "config", "error", err)
				reload.Failed(err, time.Now())
				continue
			}
			reload.Succeeded()
			lg.Info("config reloaded",
				"event", "config_reloaded", "component", "config", "targets", ag.TargetCount())
		}
	}
}
