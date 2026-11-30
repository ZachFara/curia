package main

import (
	"slices"
	"testing"
)

// MIT-397: the nav groups screens by job; a job's other screens are its tabs.
func TestWebJobsGroupScreens(t *testing.T) {
	nav := []webNav{{"/", "Today"}, {"/say", "Talk"}, {"/code", "Code"}, {"/sessions", "Sessions"}, {"/board", "Board"}, {"/new", "New"}}
	jobs, job, tabs := webJobs(nav, "/board")
	var titles []string
	for _, j := range jobs {
		titles = append(titles, j.Title)
	}
	if want := []string{"Overview", "Code", "Tasks", "New"}; !slices.Equal(titles, want) {
		t.Errorf("jobs = %v, want %v (Talk is Quick speak; an unnamed screen keeps its own entry)", titles, want)
	}
	if job != "Tasks" || len(tabs) != 2 || tabs[0].Path != "/" || tabs[1].Path != "/board" || !jobs[2].Current {
		t.Errorf("on /board: job %q tabs %v current %v", job, tabs, jobs[2].Current)
	}
	if !slices.Equal(jobs[2].Badges, []string{"/", "/board"}) {
		t.Errorf("Tasks badges = %v", jobs[2].Badges)
	}
	if jobs, job, tabs := webJobs(nav, "/code/{id}"); !jobs[1].Current || job != "" || tabs != nil {
		t.Errorf("a session's Code page: current %v, job %q, tabs %v; want Code current with no job title or tabs", jobs[1].Current, job, tabs)
	}
	if _, job, tabs := webJobs(nav, "/sessions"); job != "Overview" || tabs != nil {
		t.Errorf("Overview alone: job %q, tabs %v", job, tabs)
	}
}
