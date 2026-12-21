package server

import (
	"testing"

	"github.com/LiQingYu579/agentgate/internal/review"
	"github.com/LiQingYu579/agentgate/internal/store"
)

func TestReviewerSelection(t *testing.T) {
	models := []review.Model{{Name: "first", Efforts: []string{"low"}}, {Name: "second", Efforts: []string{"high"}}}
	for _, c := range []struct {
		agent, model, effort string
		enabled, want        bool
	}{
		{"", "", "", false, true}, {"codex", "second", "high", false, true}, {"codex", "second", "low", false, false},
		{"codex", "first", "", false, false}, {"manual", "", "", false, true}, {"manual", "first", "low", false, false},
		{"claude", "", "", false, false}, {"claude", "", "", true, true}, {"claude", "second", "high", true, false}, {"other", "", "", true, false},
	} {
		if validReviewer(models, store.Launch{ReviewAgent: c.agent, ReviewModel: c.model, ReviewEffort: c.effort}, c.enabled) != c.want {
			t.Errorf("selection %+v", c)
		}
	}
}
