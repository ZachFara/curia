package usage

import (
	"slices"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

func TestModelSplitDollarsToSessionModelTokensToSubModel(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	sessions := []model.Session{{ID: "a", Model: "opus"}, {ID: "b", Model: "sonnet"}}
	subs := map[string][]model.Subagent{"a": {
		{StartedAt: now.Add(-time.Hour), SubagentStats: model.SubagentStats{Model: "haiku", TokensIn: 1500, TokensOut: 500}},
		{StartedAt: now.Add(-48 * time.Hour), SubagentStats: model.SubagentStats{Model: "haiku", TokensIn: 9000}},
	}}
	names, usd, tok := ModelSplit([]HistRow{{Key: "a", Value: 10}, {Key: "b", Value: 3}}, sessions, subs, now.Add(-24*time.Hour), func(id string) string { return id })
	if want := []string{"opus", "sonnet", "haiku"}; !slices.Equal(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
	if usd["opus"] != 10 || tok["haiku"] != 2000 {
		t.Errorf("usd = %v, tok = %v", usd, tok)
	}
}

func TestTopKeysOrdersByTotalThenName(t *testing.T) {
	per := map[string][]Bucket{"b": {{Value: 1}, {Value: 1}}, "a": {{Value: 2}}, "c": {{Value: 5}}}
	if got, want := TopKeys(per, 2), []string{"c", "a"}; !slices.Equal(got, want) {
		t.Errorf("TopKeys = %v, want %v", got, want)
	}
}
