package main

import "strings"

// The nav is grouped by job (MIT-397): a few entries, each opening its first
// screen, with that job's other screens as tabs under the title. Routes do
// not change; a screen in the nav that no job names gets an entry of its own.

// webJobDef is one job: its screens' paths (the first is where the entry
// goes; the others are its tabs) and path prefixes that also count as the job
// (a decision's own page belongs to Decisions).
type webJobDef struct {
	Title string
	Paths []string
	Also  []string
}

var webJobDefs = []webJobDef{
	{Title: "Inbox", Paths: []string{"/inbox"}},
	{Title: "Overview", Paths: []string{"/sessions"}, Also: []string{"/session/"}},
	{Title: "Code", Paths: []string{"/code"}, Also: []string{"/code/"}},
	{Title: "Plan", Paths: []string{"/plan"}, Also: []string{"/plan/"}},
	{Title: "Tasks", Paths: []string{"/", "/board"}},
	{Title: "PRs", Paths: []string{"/prs", "/review"}, Also: []string{"/review/"}},
	{Title: "Decisions", Paths: []string{"/decisions"}, Also: []string{"/decisions/"}},
	{Title: "Audit", Paths: []string{"/timeline", "/charts"}},
	{Title: "Settings", Paths: []string{"/settings"}},
}

// webQuickSpeak is the path the Quick speak button and key open; it has no nav entry.
const webQuickSpeak = "/say"

// webJob is one nav entry as the layout draws it; Badges are the paths whose
// counts it shows.
type webJob struct {
	Title, Href string
	Current     bool
	Badges      []string
}

// webJobs groups nav (the screens on, in order) into jobs for the page at
// active, and returns the active job's title and its tabs when it has more
// than one screen and active is one of them.
func webJobs(nav []webNav, active string) (jobs []webJob, job string, tabs []webNav) {
	on := map[string]webNav{}
	for _, n := range nav {
		on[n.Path] = n
	}
	used := map[string]bool{webQuickSpeak: true}
	for _, d := range webJobDefs {
		var present []webNav
		for _, p := range d.Paths {
			if n, ok := on[p]; ok {
				present = append(present, n)
				used[p] = true
			}
		}
		if len(present) == 0 {
			continue
		}
		j := webJob{Title: d.Title, Href: present[0].Path, Current: webJobHas(d, active)}
		for _, n := range present {
			j.Badges = append(j.Badges, n.Path)
		}
		jobs = append(jobs, j)
		if j.Current && webTabOf(present, active) {
			job = d.Title
			if len(present) > 1 {
				tabs = present
			}
		}
	}
	for _, n := range nav { // a screen no job names keeps an entry of its own
		if !used[n.Path] {
			jobs = append(jobs, webJob{Title: n.Title, Href: n.Path, Current: n.Path == active, Badges: []string{n.Path}})
		}
	}
	return jobs, job, tabs
}

func webJobHas(d webJobDef, active string) bool {
	for _, p := range d.Paths {
		if p == active {
			return true
		}
	}
	for _, p := range d.Also {
		if strings.HasPrefix(active, p) {
			return true
		}
	}
	return false
}

func webTabOf(tabs []webNav, active string) bool {
	for _, n := range tabs {
		if n.Path == active {
			return true
		}
	}
	return false
}
