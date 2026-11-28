package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/lifecycle"
	"github.com/ZachFara/curia/internal/model"
	"github.com/ZachFara/curia/internal/testkit"
)

// "make a new window in the repository", confirmed in the say view, opens
// a window in the repository's tmux session at its checkout and runs
// curia launch with the message id: no task id, and the text never
// reaches tmux.
func TestSayNewSessionOpensWindow(t *testing.T) {
	repo := filepath.Join(testkit.HermeticGit(t), "api-server")
	testkit.GitInit(t, repo, "main")
	db, fake, c := sayWorld(t, saySession("S1", "%1", repo, "main"))
	prevBin, prevWait := lifecycle.SpawnBin, saySessionWait
	lifecycle.SpawnBin = func() (string, error) { return testkit.SpawnTestBin, nil }
	saySessionWait = 0
	t.Cleanup(func() { lifecycle.SpawnBin, saySessionWait = prevBin, prevWait })
	sayUseRouter(t, sayReply(sayEnvelope(t,
		`{"target":"r1","kind":"session","confidence":0.9,"runner_up":"","runner_up_confidence":0}`)))
	sayDriveView(t, c, sayEnter)
	out, _, err := sayRun(t, strings.NewReader(""), "make a new window in the api-server; $(touch x)")
	if err != nil {
		t.Fatal(err)
	}
	m := sayLast(t, db)
	if m.Kind != model.KindSession || m.TargetRepo != repo || m.TargetSession != "" || m.TargetTask != "" ||
		m.Status != model.MsgDelivered || m.DeliveredVia != model.ViaApplied || m.ResultRef != "%100" {
		t.Errorf("message = %+v, want a delivered session message for %s, ref %%100", m, repo)
	}
	want := "NewWindow api-server M-1 " + repo + "  " + testkit.SpawnTestBin + " launch M-1"
	var calls []string
	for _, call := range fake.Calls {
		if strings.HasPrefix(call, "NewWindow ") {
			calls = append(calls, call)
		}
	}
	if len(calls) != 1 || calls[0] != want {
		t.Errorf("window calls = %q, want %q", calls, want)
	}
	if !strings.Contains(out, "session → ") || strings.Contains(strings.Join(fake.Calls, "\n"), "touch") {
		t.Errorf("output %q; calls %q", out, fake.Calls)
	}
}
