package main

import (
	"fmt"
	"strings"
	"testing"
)

func figureSVG(t *testing.T, id string) string {
	t.Helper()
	var b strings.Builder
	t0, err := webLayout().Clone() // executing the shared set would stop later Clones
	if err == nil {
		err = t0.ExecuteTemplate(&b, "fig", sessionFigure(id))
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestSessionFigure(t *testing.T) {
	first, again := figureSVG(t, "abc"), figureSVG(t, "abc")
	if first != again {
		t.Fatal("same id must give the same figure")
	}
	seen := map[string]bool{}
	for i := range 200 {
		seen[figureSVG(t, fmt.Sprint("sess-", i))] = true
	}
	if len(seen) < 100 {
		t.Fatalf("only %d distinct figures in 200 ids", len(seen))
	}
	out := figureSVG(t, `"><script>alert(1)</script>`)
	if strings.Contains(out, "script") || strings.Contains(out, "alert") || !strings.Contains(out, `aria-hidden="true"`) {
		t.Fatalf("unsafe output: %s", out)
	}
}
