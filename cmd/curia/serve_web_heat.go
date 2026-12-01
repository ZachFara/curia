package main

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZachFara/curia/internal/usage"
)

const (
	heatHistory = 7 * 24 * time.Hour
	heatRefresh = 30 * time.Second // the week's rates and the load are re-read at most this often
)

// webHeat is how hard the owner is using Claude right now, for the composer's
// thinking grid: the 10-minute spend rate ranked within the week's active
// minutes, and the CPU load. Read on the Code poll, cached between polls.
type webHeat struct {
	mu    sync.Mutex
	at    time.Time
	heat  float64
	tip   string
	load  func() float64 // load average over cores; tests replace it
	ready bool
}

// heatNow returns heat 0..1 and the tooltip; a failed read leaves the grid cool.
func (w *serveWeb) heatNow(ctx context.Context, now time.Time) (float64, string) {
	h := &w.heatSrc
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ready && now.Sub(h.at) < heatRefresh {
		return h.heat, h.tip
	}
	cost, err := w.Store.CostSince(ctx, now.Add(-heatHistory))
	if err != nil {
		return 0, ""
	}
	rates, cur := usage.HeatRates(cost, now)
	load := heatLoad
	if h.load != nil {
		load = h.load
	}
	cpu, rank := load(), usage.HeatRank(rates, cur)
	h.at, h.ready = now, true
	h.heat = usage.Heat(rank, cpu)
	h.tip = fmt.Sprintf("$%.2f/h · hotter than %.0f%% of your week · CPU %.0f%%", cur, rank*100, min(cpu, 1)*100)
	return h.heat, h.tip
}

// heatLoad is the one-minute load average over the cores, 0 when unknown.
func heatLoad() float64 {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "sysctl", "-n", "vm.loadavg").Output()
	if err != nil {
		return 0
	}
	f := strings.Fields(strings.Trim(strings.TrimSpace(string(out)), "{}"))
	if len(f) == 0 {
		return 0
	}
	l, _ := strconv.ParseFloat(f[0], 64)
	return l / float64(runtime.NumCPU())
}
