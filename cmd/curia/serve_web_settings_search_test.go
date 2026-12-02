package main

import (
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/config"
)

func TestSettingsSearchRanking(t *testing.T) {
	keys := config.Keys()
	for _, c := range []struct{ q, top string }{
		{"dark", "web.theme"},
		{"col" + "our", "web.palette"},
		{"idle", "activity.idle_cap"},
		{"permis" + "ions", "agent."},
		{"spend", "cost."},
		{"money", "cost."},
		{"notify", "notify_"},
	} {
		got := rankSettingKeys(c.q, keys, true)
		if len(got) == 0 || !strings.HasPrefix(got[0], c.top) {
			t.Errorf("%q: top %v, want prefix %s", c.q, got[:min(3, len(got))], c.top)
		}
	}
	if got := rankSettingKeys("theme dark", keys, true); len(got) == 0 || got[0] != "web.theme" {
		t.Errorf("two words: %v", got)
	}
	if got := rankSettingKeys("zzzqq", keys, true); len(got) != 0 {
		t.Errorf("nonsense matched %v", got)
	}
}
