package source

import "testing"

func TestDescribeAddressHidesLogins(t *testing.T) {
	for address, want := range map[string]string{
		"https://github.com/owner/repo.git":             "github.com/owner/repo",
		"https://user:token@github.com/owner/repo":      "github.com/owner/repo",
		"https://token@github.com:8443/owner/repo.git/": "github.com/owner/repo",
		"git@github.com:owner/repo.git":                 "github.com/owner/repo",
		"ssh://git@example.com:2222/team/repo.git":      "example.com/team/repo",
		"work-alias:owner/repo":                         "work-alias/owner/repo",
		"/home/me/projects/repo.git":                    "repo",
		"../repo":                                       "repo",
		"https://user:p@ss@github.com/owner/repo":       "github.com/owner/repo",
		"/": "remote repository",
	} {
		if got := describeAddress(address); got != want {
			t.Errorf("%s: got %q, want %q", address, got, want)
		}
	}
}
