package main

import "testing"

func TestLevelAllows(t *testing.T) {
	engagements := []string{"probe", "assistant", "question", "review", "consultancy", "discussion"}
	for _, level := range []string{"owner", "full", "bounded"} {
		for _, engagement := range engagements {
			want := level != "bounded" || engagement == "probe"
			if got := levelAllows(level, engagement); got != want {
				t.Errorf("levelAllows(%q, %q) = %v, want %v", level, engagement, got, want)
			}
		}
	}
}
