package transcribe

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// T208 (FR-083, SC-015; measured 28/11 on a public CORAA excerpt and the staged meeting): the words the Go path loses are lost by the model
// that hears, not by the cut, the joining or the review. Asked for the text "palavra por palavra", it still cleans the speech: it drops the
// short words of spontaneous speech (repetitions, the "é" between items, restarts) and spells the numbers out, losing the decimal comma
// ("2,5 milhões" heard as "dois cinco milhões", "99,5%" as "noventa e nove cinco por cento"). The instruction asks for the speech as said and
// the numbers in digits.
func TestTheListenerIsAskedForTheSpeechAsSaidAndTheNumbersInDigits(t *testing.T) {
	media := recording(t)
	f := &fake{whisper: map[string]int{}}
	server := f.server(t)
	defer server.Close()
	cfg := config(server.URL)
	cfg.Terms = "BGV"
	if _, err := Run(context.Background(), cfg, media, nil, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if len(f.listened) == 0 {
		t.Fatal("the listener was not asked")
	}
	sent, _ := json.Marshal(f.listened[0]["messages"])
	asked := string(sent)
	if at := strings.Index(asked, `"text":`); at >= 0 {
		asked = asked[at:] // the instruction, not the audio
	}
	for _, want := range []string{"repetições", "hesitações", "frases interrompidas", "Não corrija", "números com algarismos", "BGV"} {
		if !strings.Contains(asked, want) {
			t.Fatalf("the listener is not asked for %q: %s", want, asked)
		}
	}
}
