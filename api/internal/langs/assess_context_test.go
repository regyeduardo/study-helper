package langs

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
)

type fakeContextAI struct {
	replies []string
	calls   int
}

func (f *fakeContextAI) Chat(_ context.Context, _ ai.Model, _ string, _ bool) (string, error) {
	idx := f.calls
	if idx >= len(f.replies) {
		idx = len(f.replies) - 1
	}
	f.calls++
	return f.replies[idx], nil
}

func TestAssessContextDualChannelMasteryAndFIRe(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	_, _ = AddLanguage(db, ana, "en", "", "", now)

	// Seed prerequisite item (verb_to_be already mastered) and target item (present_continuous needing verb_to_be)
	_, _ = db.Exec(`INSERT INTO lang_items (user_id, language, id, area, kind, axis, subcategory, roadmap_node_id, label, meaning, data, stage, source, created_at, updated_at)
		VALUES
		(?, 'en', 'verb_to_be', 'gramatica', 'structure', 'sistema_verbal', 'Verbo to be', 'en.a1.verb_to_be', 'be', 'ser/estar', '{}', 2, 'text', ?, ?),
		(?, 'en', 'present_continuous', 'gramatica', 'structure', 'sistema_verbal', 'Present Continuous', 'en.a2.present_continuous', 'be + -ing', 'ação acontecendo agora', '{}', 2, 'text', ?, ?)`,
		ana, Stamp(now), Stamp(now), ana, Stamp(now), Stamp(now))
	_, _ = db.Exec(`INSERT INTO lang_item_needs (user_id, language, item_id, needs_id) VALUES (?, 'en', 'present_continuous', 'verb_to_be')`, ana)

	origPrereqDue := Stamp(now.Add(24 * time.Hour))
	_, _ = db.Exec(`INSERT INTO lang_structure_state (user_id, language, item_id, roadmap_node_id, status, written_proven, spoken_proven, fsrs_state, stability, due_at, scheduled_days, reps, updated_at)
		VALUES (?, 'en', 'verb_to_be', 'en.a1.verb_to_be', 'mastered', 1, 1, 'review', 5, ?, 3, 2, ?)`, ana, origPrereqDue, Stamp(now))

	cat := NewCatalog(db, nil)
	chKey, err := cat.PutChallenge(context.Background(), "en", RealContextChallenge{
		VariantGroup:  "v1",
		Stage:         StageGrammar,
		CEFR:          "A2",
		SituationPt:   "Explique ao amigo que ela está estudando agora.",
		PromptText:    "What is Anna doing right now?",
		TargetItemIDs: []string{"present_continuous"},
	}, now)
	if err != nil {
		t.Fatalf("PutChallenge: %v", err)
	}
	_, _ = db.Exec(`INSERT INTO lang_user_challenges (id, user_id, language, challenge_key, stage, status, due_at, created_at, updated_at)
		VALUES ('ch1', ?, 'en', ?, 2, 'pending', ?, ?, ?)`, ana, chKey, Stamp(now), Stamp(now), Stamp(now))

	passJSON, _ := json.Marshal(map[string]any{
		"pass":              true,
		"overallFeedbackPt": "Uso perfeito do Present Continuous para ação em andamento.",
		"correction":        "",
		"items": []map[string]any{
			{"itemId": "present_continuous", "passed": true, "avoided": false, "feedbackPt": "Formou corretamente 'is studying'."},
		},
	})
	failJSON, _ := json.Marshal(map[string]any{
		"pass":              false,
		"overallFeedbackPt": "Você usou Present Simple em vez de Present Continuous.",
		"correction":        "She is studying right now.",
		"items": []map[string]any{
			{"itemId": "present_continuous", "passed": false, "avoided": false, "feedbackPt": "Para ação acontecendo agora, use is + verbo-ing."},
		},
	})
	fakeAI := &fakeContextAI{replies: []string{string(passJSON), string(passJSON), string(failJSON)}}
	assessor := &ContextAssessor{
		DB:      db,
		AI:      fakeAI,
		Models:  []ai.Model{{ID: "test-model", Provider: "openrouter"}},
		Catalog: cat,
		Now:     func() time.Time { return now },
	}

	// 1. Written pass -> status becomes 'partial' (writtenProven=true, spokenProven=false) + FIRe credits verb_to_be!
	res1, err := assessor.Assess(context.Background(), AssessContextRequest{
		UserID:       ana,
		Language:     "en",
		ChallengeID:  "ch1",
		ChallengeKey: chKey,
		Channel:      "write",
		Response:     "She is studying right now.",
	})
	if err != nil {
		t.Fatalf("Assess write: %v", err)
	}
	if !res1.Pass || len(res1.ItemResults) != 1 || res1.ItemResults[0].NewStatus != StatusPartial {
		t.Fatalf("expected partial after written-only pass, got %+v", res1)
	}
	if !res1.ItemResults[0].WrittenProven || res1.ItemResults[0].SpokenProven {
		t.Fatalf("expected written=true spoken=false, got %+v", res1.ItemResults[0])
	}
	if len(res1.FireCredited) == 0 || res1.FireCredited[0] != "verb_to_be" {
		t.Fatalf("expected FIRe implicit credit for prerequisite verb_to_be, got %+v", res1.FireCredited)
	}

	// 2. Later spaced spoken pass (using transcript text directly in test without audio) -> promotes to 'mastered'!
	assessor.Now = func() time.Time { return now.Add(24 * time.Hour) }
	res2, err := assessor.Assess(context.Background(), AssessContextRequest{
		UserID:       ana,
		Language:     "en",
		ChallengeID:  "ch1",
		ChallengeKey: chKey,
		Channel:      "speak",
		Response:     "She is studying right now.",
	})
	if err != nil {
		t.Fatalf("Assess speak: %v", err)
	}
	if !res2.Pass || res2.ItemResults[0].NewStatus != StatusMastered {
		t.Fatalf("expected mastered after both written+spoken proven, got %+v", res2)
	}

	// 3. Days later: unexpected check FAILS -> honest regression to 'regressed' + remediation + due > 30m!
	dayLater := now.Add(72 * time.Hour)
	assessor.Now = func() time.Time { return dayLater }
	res3, err := assessor.Assess(context.Background(), AssessContextRequest{
		UserID:       ana,
		Language:     "en",
		ChallengeID:  "ch1",
		ChallengeKey: chKey,
		Channel:      "write",
		Response:     "She studies right now.",
		Unexpected:   true,
	})
	if err != nil {
		t.Fatalf("Assess unexpected fail: %v", err)
	}
	if res3.Pass || res3.ItemResults[0].NewStatus != StatusRegressed {
		t.Fatalf("expected honest regression to regressed on unexpected fail, got %+v", res3)
	}
	if len(res3.RemediationItemIDs) != 1 || res3.RemediationItemIDs[0] != "present_continuous" {
		t.Fatalf("expected remediationItemIds=[present_continuous], got %+v", res3.RemediationItemIDs)
	}
	due3, _ := time.Parse("2006-01-02T15:04:05.000Z", res3.ItemResults[0].DueAt)
	if due3.Sub(dayLater) <= 30*time.Minute {
		t.Fatalf("expected fail due > 30m, got %v", due3.Sub(dayLater))
	}
}
