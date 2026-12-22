package main

import (
	"testing"
	"time"
)

func TestShortAge(t *testing.T) {
	now := time.Now()
	cases := []struct {
		at   time.Time
		want string
	}{
		{now.Add(-20 * time.Second), "now"},
		{now.Add(-5 * time.Minute), "5m"},
		{now.Add(-2 * time.Hour), "2h"},
		{now.Add(-48 * time.Hour), "2d"},
	}
	for _, c := range cases {
		if got := shortAge(c.at); got != c.want {
			t.Fatalf("shortAge()=%q want %q", got, c.want)
		}
	}
}

func TestFit(t *testing.T) {
	if got := fit("abcdefgh", 5); got != "abcd…" {
		t.Fatalf("fit()=%q", got)
	}
	if got := fit("abc", 5); got != "abc" {
		t.Fatalf("fit()=%q", got)
	}
}
