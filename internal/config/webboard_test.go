package config

import "testing"

func TestWebBoardDefaultsAndSet(t *testing.T) {
	if b := Default().Web.Board; !b.Repo || !b.Session || !b.BlockedBy || !b.Points || !b.Cost || !b.Time || b.Review || b.Priority {
		t.Fatalf("defaults = %+v", b)
	}
	c, _, err := Resolve(layerRepo(t, "[web.board]\ncost = false\nrepo = false\n", ""))
	if err != nil || c.Web.Board.Cost || c.Web.Board.Repo {
		t.Fatalf("user file: %+v, %v", c.Web.Board, err)
	}
}
