package langs

import (
	"testing"
	"time"
)

func TestCanonicalRoadmapCatalogHasA1ToC2(t *testing.T) {
	for _, code := range []string{"en", "es", "fr"} {
		nodes := CanonicalRoadmap(code)
		if len(nodes) < 14 {
			t.Fatalf("%s roadmap too small: %d nodes", code, len(nodes))
		}
		seenCEFR := map[string]bool{}
		byID := map[string]bool{}
		for _, n := range nodes {
			seenCEFR[n.CEFR] = true
			byID[n.ID] = true
		}
		for _, level := range []string{"A1", "A2", "B1", "B2", "C1", "C2"} {
			if !seenCEFR[level] {
				t.Fatalf("%s roadmap missing CEFR level %s", code, level)
			}
		}
		for _, n := range nodes {
			for _, prereq := range n.Prerequisites {
				if !byID[prereq] {
					t.Fatalf("%s node %s references unknown prerequisite %s", code, n.ID, prereq)
				}
			}
		}
	}
}

func TestRoadmapCalibrationProgressionAndRegression(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	if _, err := AddLanguage(db, ana, "en", "", "", now); err != nil {
		t.Fatalf("add lang: %v", err)
	}

	// Map Present Continuous item automatically to a canonical A2 roadmap node
	nodeID := ResolveRoadmapNode("en", Item{
		Axis:        AxisVerbSystem,
		Subcategory: "Present Continuous",
		Label:       "Present Continuous",
		Kind:        "structure",
	})
	if nodeID == "" {
		t.Fatalf("expected canonical roadmap node for Present Continuous")
	}

	// Simulate first-text promotion to mastered
	change, err := UpdateRoadmapNode(db, ana, "en", nodeID, StatusMastered, true, now)
	if err != nil {
		t.Fatalf("update roadmap: %v", err)
	}
	if change == nil || change.Delta != "progressed" || change.To != StatusMastered {
		t.Fatalf("expected progressed -> mastered, got %+v", change)
	}

	view, err := GetRoadmap(db, ana, "en", now)
	if err != nil {
		t.Fatalf("get roadmap: %v", err)
	}
	if !view.Calibrated {
		t.Fatalf("expected roadmap calibrated after first evidence")
	}
	if view.Summary.Mastered != 1 || len(view.RecentProgressions) != 1 {
		t.Fatalf("unexpected roadmap summary: %+v progs=%d", view.Summary, len(view.RecentProgressions))
	}

	// Now fail an unexpected test -> honest regression to regressed ("Precisa reforço")
	reg, err := UpdateRoadmapNode(db, ana, "en", nodeID, StatusRegressed, false, now.Add(48*time.Hour))
	if err != nil {
		t.Fatalf("regress roadmap: %v", err)
	}
	if reg == nil || reg.Delta != "regressed" || reg.To != StatusRegressed {
		t.Fatalf("expected regressed delta, got %+v", reg)
	}
	view2, err := GetRoadmap(db, ana, "en", now.Add(48*time.Hour))
	if err != nil {
		t.Fatalf("get roadmap 2: %v", err)
	}
	if view2.Summary.Regressed != 1 || len(view2.RecentRegressions) != 1 {
		t.Fatalf("expected 1 regression in roadmap, got %+v regs=%d", view2.Summary, len(view2.RecentRegressions))
	}
}
