package config

import (
	"testing"
	"time"
)

func TestPRWatchDefaultsAndPolicy(t *testing.T) {
	if d := Default().PRWatch; d.Enabled || d.Interval != 2*time.Minute {
		t.Fatalf("defaults = %+v, want off, 2m", d)
	}
	on := "[pr_watch]\nenabled = true\ninterval = \"2m\"\n"
	for _, c := range []struct {
		name, user, repo string
		want             PRWatch
		refusedKey       string
	}{
		{"repo cannot enable", "", "[pr_watch]\nenabled = true\n", PRWatch{false, 2 * time.Minute}, "pr_watch.enabled"},
		{"repo cannot shorten interval", on, "[pr_watch]\ninterval = \"1m\"\n", PRWatch{true, 2 * time.Minute}, "pr_watch.interval"},
		{"repo may disable", on, "[pr_watch]\nenabled = false\n", PRWatch{false, 2 * time.Minute}, ""},
		{"repo may lengthen the interval", on, "[pr_watch]\ninterval = \"10m\"\n", PRWatch{true, 10 * time.Minute}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, rep, err := Resolve(layerRepo(t, c.user, c.repo))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.PRWatch != c.want {
				t.Errorf("effective = %+v, want %+v", cfg.PRWatch, c.want)
			}
			if c.refusedKey != "" && !refused(rep, c.refusedKey) {
				t.Errorf("%s not refused: %+v", c.refusedKey, rep.Refused)
			}
		})
	}
}

func TestPRWatchRejectsBadInterval(t *testing.T) {
	for _, iv := range []string{"30s", "59s", "25h"} {
		if _, _, err := Resolve(layerRepo(t, "[pr_watch]\ninterval = \""+iv+"\"\n", "")); err == nil {
			t.Errorf("interval %s was accepted", iv)
		}
	}
	if _, _, err := Resolve(layerRepo(t, "[pr_watch]\ninterval = \"1m\"\n", "")); err != nil {
		t.Errorf("1m refused: %v", err)
	}
}

func TestCairnSyncDefaultsAndValidation(t *testing.T) {
	if c := Default().Cairn; c.SyncEvery != 5*time.Minute || c.Projects == nil || len(c.Projects) != 0 {
		t.Fatalf("defaults = %+v, want 5m and no projects", c)
	}
	if got, _ := Get(func() Config { c := Default(); c.Cairn.SyncEvery = 0; return c }(), "cairn.sync_every"); got != "off" {
		t.Errorf("sync_every 0 shows %q, want off", got)
	}
	for _, bad := range []string{"[cairn.projects]\n\"a b;x\" = \"/tmp\"\n", "[cairn.projects]\ncuria = \"rel/path\"\n", "[cairn]\nsync_every = \"10s\"\n"} {
		if _, _, err := Resolve(layerRepo(t, bad, "")); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	cfg, _, err := Resolve(layerRepo(t, "[cairn]\nsync_every = \"0s\"\n[cairn.projects]\ncuria = \"/tmp/curia\"\n", ""))
	if err != nil || cfg.Cairn.SyncEvery != 0 || cfg.Cairn.Projects["curia"] != "/tmp/curia" {
		t.Errorf("valid file: %+v, %v", cfg.Cairn, err)
	}
}
