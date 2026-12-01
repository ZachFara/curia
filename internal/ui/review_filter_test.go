package ui

import (
	"strings"
	"testing"
)

// f shows the reviews of the next project and back to all; the shown review's detail is read for it.
func TestReviewProjectFilterCycles(t *testing.T) {
	a, b := rvDetail(1), rvDetail(2)
	b.Task.Repo = "/src/web-app"
	src := &fakeReviews{}
	src.set(a, b)
	r := openReview(t, src, ReviewOptions{})
	if out := r.m.View(); !strings.Contains(out, " of 2") {
		t.Fatalf("all projects:\n%s", out)
	}
	r.at(reviewGap, "f") // api-server
	if out := r.m.View(); !strings.Contains(out, "review 1 of 1") || !strings.Contains(out, "T-41") {
		t.Errorf("first project:\n%s", out)
	}
	r.at(reviewGap, "f") // web-app
	if out := r.m.View(); !strings.Contains(out, "review 1 of 1") || !strings.Contains(out, "T-42") || strings.Contains(out, "T-41") {
		t.Errorf("second project:\n%s", out)
	}
	r.at(reviewGap, "f") // all
	if out := r.m.View(); !strings.Contains(out, " of 2") {
		t.Errorf("all again:\n%s", out)
	}
}

// The pinned skills' run state is a section of the review.
func TestReviewShowsSkillEvidence(t *testing.T) {
	d := rvDetail(1)
	d.Skills = []ReviewSkill{{Name: "simplify", Text: "ran 5m ago on abc1234"}, {Name: "security-review", Text: "not run"}}
	src := &fakeReviews{}
	src.set(d)
	out := openReview(t, src, ReviewOptions{}).m.View()
	for _, want := range []string{"Skills on the head:", "simplify: ran 5m ago on abc1234", "security-review: not run"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}
