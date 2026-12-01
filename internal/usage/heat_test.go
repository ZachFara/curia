package usage

import (
	"math"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/model"
)

func TestHeatMapping(t *testing.T) {
	for _, c := range []struct{ rank, cpu, want float64 }{
		{0.05, 0, 0}, {0.10, 0, 0}, {0.71, 0, 0.7625}, {0.90, 0, 1}, {1, 0, 1}, {0.05, 0.6, 0.3}, {0.71, 0.4, 0.7625}, {0, 3, 0.5},
	} {
		if got := Heat(c.rank, c.cpu); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("Heat(%v, %v) = %v, want %v", c.rank, c.cpu, got, c.want)
		}
	}
}

func TestHeatRatesAndRank(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return now.Add(time.Duration(m) * time.Minute) }
	cost := []model.CostSample{
		{SessionID: "a", At: at(-30), CostUSD: 5},
		{SessionID: "a", At: at(-20), CostUSD: 6},
		{SessionID: "a", At: at(-5), CostUSD: 7},
		{SessionID: "a", At: at(0), CostUSD: 8},
	}
	rates, cur := HeatRates(cost, now)
	if cur != 12 { // $2 over the last 10 minutes
		t.Errorf("cur = %v, want 12", cur)
	}
	if got := HeatRank(rates, cur); got != 1 {
		t.Errorf("rank of the top rate = %v, want 1", got)
	}
	if got := HeatRank(rates, 0.001); got != 0 {
		t.Errorf("rank below all = %v, want 0", got)
	}
	if got := HeatRank(nil, 5); got != 0 {
		t.Errorf("rank with no history = %v, want 0", got)
	}
}
