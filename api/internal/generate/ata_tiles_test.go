package generate

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207: who speaks by the call's tiles, the tables of src/test/generation/speakers-from-tiles.test.ts.

type tileTurn struct {
	id         string
	start, end float64
}

func tileRecording(turns []tileTurn) transcribe.Recording {
	rec := transcribe.Recording{}
	seen := map[string]bool{}
	voices := 0
	for _, turn := range turns {
		rec.Blocks = append(rec.Blocks, transcribe.Block{Speaker: turn.id, Start: turn.start, End: turn.end, Text: fmt.Sprintf("fala %g", turn.start)})
		if seen[turn.id] {
			continue
		}
		seen[turn.id] = true
		name := "Você"
		if turn.id != "mic" {
			voices++
			name = fmt.Sprintf("Falante %d", voices)
		}
		rec.Speakers = append(rec.Speakers, transcribe.Speaker{ID: turn.id, Name: name, Suggested: true})
	}
	return rec
}

// tileFrames gives the moment itself as the still; tileVision says who is lit then.
type tileFrames struct{}

func (tileFrames) Full(_ context.Context, at float64) (string, error) {
	return "quadro," + strconv.FormatFloat(at, 'f', -1, 64), nil
}
func (tileFrames) Crop(ctx context.Context, at float64, _ transcribe.Box) (string, error) {
	return tileFrames{}.Full(ctx, at)
}

type tileVision struct {
	seeingAta
	who   func(at float64) (string, error)
	among func(at float64, prompt string) string
	tiles []string
}

func (v *tileVision) See(_ context.Context, images []string, prompt string, _ int) (string, error) {
	questions, _ := screenPrompts()
	at, _ := strconv.ParseFloat(strings.TrimPrefix(images[0], "quadro,"), 64)
	switch {
	case prompt == questions.Tiles:
		return `{"quadros": ["` + strings.Join(v.tiles, `", "`) + `"]}`, nil
	case prompt == questions.Who:
		name, err := v.who(at)
		return "```json\n{\"falando\": \"" + name + "\"}\n```", err
	case v.among != nil:
		return `{"falando": "` + v.among(at, prompt) + `"}`, nil
	}
	return "", errors.New("prompt inesperado")
}

func TestTheVoicesAreNamedByTheTilesOfTheCall(t *testing.T) {
	all := []string{"Ana Souza", "Bruno Lima", "Regy Niles"}
	meeting := []tileTurn{{"s1", 0, 10}, {"s1", 10, 20}, {"s1", 20, 30}, {"s2", 30, 40}, {"s2", 40, 50}, {"s2", 50, 60}, {"mic", 60, 70}, {"mic", 70, 80}, {"mic", 80, 90}}
	byTime := func(at float64) string {
		switch {
		case at < 30:
			return "Ana Souza"
		case at < 60:
			return "Bruno Lima"
		}
		return ""
	}
	lit := func(base func(at float64) string, rest string) func(at float64) string {
		return func(at float64) string {
			if at < 60 {
				return base(at)
			}
			return rest
		}
	}
	upTo := func(limit float64, name, rest string) func(at float64) string {
		return func(at float64) string {
			if at < limit {
				return name
			}
			return rest
		}
	}
	alone := []tileTurn{{"s1", 0, 10}, {"s1", 10, 20}, {"s1", 20, 30}, {"mic", 60, 72}, {"mic", 75, 77}, {"mic", 80, 82}, {"mic", 85, 87}}
	guessed := []tileTurn{{"s0", 0, 10}, {"s0", 10, 20}, {"s2", 30, 40}, {"s2", 40, 50}, {"mic", 60, 70}, {"mic", 70, 80}}
	guessedNames := []string{"Henrique", "Luan", "Você"}
	guessedTiles := []string{"Henrique Souza", "Natália Lenza", "Regy Niles"}
	cases := []struct {
		name  string
		turns []tileTurn
		names []string
		who   func(at float64) string
		tiles []string
		among func(at float64, prompt string) string
		want  string
	}{
		{"majority, the microphone gets what is left", meeting, nil, byTime, all, nil, "Ana Souza|Bruno Lima|Regy Niles"},
		{"the microphone never stays Você", meeting, nil, lit(byTime, "Ana Souza"), all, nil, "Ana Souza|Bruno Lima|Regy Niles"},
		{"no tile left: its own vote", meeting, nil, lit(byTime, "Carla Dias"), []string{"Ana Souza", "Bruno Lima"}, nil, "Ana Souza|Bruno Lima|Carla Dias"},
		{"one vote is enough for a free name", []tileTurn{{"s1", 0, 10}, {"s1", 10, 20}, {"s2", 30, 40}, {"s1", 40, 50}, {"s1", 50, 60}, {"s1", 60, 70}}, nil, func(at float64) string {
			if at >= 30 && at < 40 {
				return "Bruno Lima"
			}
			return "Ana Souza"
		}, all, nil, "Ana Souza|Bruno Lima"},
		{"two voices, one name: more votes win", []tileTurn{{"s1", 0, 10}, {"s1", 10, 20}, {"s1", 20, 30}, {"s2", 30, 40}, {"s2", 40, 50}}, nil, func(float64) string { return "Ana Souza" }, all, nil, "Ana Souza|Bruno Lima"},
		{"never a name guessed from the conversation", guessed, guessedNames, func(at float64) string {
			switch {
			case at < 30:
				return "Natália Lenza"
			case at >= 60 && at < 70:
				return "Henrique Souza"
			}
			return ""
		}, guessedTiles, nil, "Natália Lenza|Henrique Souza|Regy Niles"},
		{"a weak vote for a free name", guessed, guessedNames, func(at float64) string {
			switch {
			case at < 30:
				return "Natália Lenza"
			case at == 35:
				return "Henrique Souza"
			}
			return ""
		}, guessedTiles, nil, "Natália Lenza|Henrique Souza|Regy Niles"},
		{"the tile lit when the microphone speaks", []tileTurn{{"s1", 0, 10}, {"s1", 10, 20}, {"s1", 20, 30}, {"mic", 60, 70}, {"mic", 70, 80}, {"mic", 80, 90}}, nil, upTo(30, "Ana Souza", "Regy Niles"), all, nil, "Ana Souza|Regy Niles"},
		{"the microphone that has its real name keeps it", []tileTurn{{"s1", 0, 10}, {"s1", 10, 20}, {"s1", 20, 30}, {"mic", 60, 70}, {"mic", 70, 80}}, []string{"Falante 1", "Regy Niles"}, upTo(30, "Ana Souza", ""), all, nil, "Ana Souza|Regy Niles"},
		{"the short blocks of the microphone vote too", alone, nil, func(at float64) string {
			if at < 30 || at == 66 {
				return "Ana Souza"
			}
			return "Regy Niles"
		}, all, nil, "Ana Souza|Regy Niles"},
		{"the microphone asked only among the tiles left", alone, nil, func(float64) string { return "Ana Souza" }, all, func(at float64, prompt string) string {
			if strings.Contains(prompt, "Bruno Lima e Regy Niles") && strings.Contains(prompt, "Bruno Lima | Regy Niles") && at >= 60 {
				return "Regy Niles"
			}
			return ""
		}, "Ana Souza|Regy Niles"},
		{"a voice never takes the name of who recorded", []tileTurn{{"s1", 0, 10}, {"s1", 10, 20}, {"s1", 20, 30}, {"mic", 60, 70}}, []string{"Falante 1", "Regy Niles"}, upTo(30, "Regy Niles", ""), all, nil, "Ana Souza|Regy Niles"},
		{"the name a tile gave to another voice leaves the one that had it", []tileTurn{{"s1", 0, 10}, {"s1", 10, 20}, {"s2", 30, 40}, {"s2", 40, 50}, {"s3", 60, 70}, {"s3", 70, 80}}, []string{"Falante 1", "Falante 2", "Bruno Lima"}, byTime, []string{"Ana Souza", "Bruno Lima"}, nil, "Ana Souza|Bruno Lima|Falante 1"},
	}
	for _, c := range cases {
		rec := tileRecording(c.turns)
		for i, name := range c.names {
			rec.Speakers[i].Name = name
		}
		vision := &tileVision{who: func(at float64) (string, error) { return c.who(at), nil }, among: c.among, tiles: c.tiles}
		named, _, tiles, err := speakersFromTiles(context.Background(), rec, tileFrames{}, vision)
		if err != nil || strings.Join(tiles, "|") != strings.Join(c.tiles, "|") {
			t.Fatalf("%s: %v %v", c.name, err, tiles)
		}
		got := []string{}
		for _, speaker := range named.Speakers {
			got = append(got, speaker.Name)
		}
		if strings.Join(got, "|") != c.want {
			t.Fatalf("%s: %v, want %s", c.name, got, c.want)
		}
	}
	// a look that fails takes nothing else down
	vision := &tileVision{who: func(at float64) (string, error) {
		if at == 5 || at == 45 {
			return "", errors.New("timeout")
		}
		return byTime(at), nil
	}, tiles: all}
	named, votes, _, err := speakersFromTiles(context.Background(), tileRecording(meeting), tileFrames{}, vision)
	if err != nil || named.Speakers[0].Name != "Ana Souza" || named.Speakers[1].Name != "Bruno Lima" || votes[0] != (TileVote{ID: "s1", Name: "Ana Souza", Votes: 2, Total: 2}) || named.Speakers[0].Suggested {
		t.Fatalf("%v %+v %+v", err, named.Speakers, votes)
	}
	// cancelled, it stops
	ctx, cancel := context.WithCancel(context.Background())
	stopping := &tileVision{who: func(at float64) (string, error) { cancel(); return "", context.Canceled }, tiles: all}
	if _, _, _, err := speakersFromTiles(ctx, tileRecording(meeting), tileFrames{}, stopping); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	// no speech, no look
	if _, _, _, err := speakersFromTiles(context.Background(), transcribe.Recording{Speakers: []transcribe.Speaker{{ID: "mic", Name: "Você"}}}, tileFrames{}, &tileVision{who: func(float64) (string, error) { t.Error("looked"); return "", nil }}); err != nil {
		t.Fatal(err)
	}
}
