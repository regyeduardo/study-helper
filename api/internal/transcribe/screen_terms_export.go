package transcribe

// T207: what the Ata with the screen (api/internal/generate, ata_screen.go) shares with the screen reading of the transcription: the
// terms of the OCR (screen-terms.ts) and the rule of distinct names (turns.ts).

// SureReading is how sure an OCR reading must be to be exact text (SURE).
const SureReading = sure

// TermsIn are the names, acronyms, codes, numbers and addresses in one OCR reading (termsIn).
func TermsIn(text string) []string { return termsIn(text) }

// VoteTerms: one vote per screen; the sure readings decide (voteTerms).
func VoteTerms(screens [][]OcrText) ScreenTerms { return voteTerms(screens) }

// DistinctNames: no two voices end with the same name (distinctNames).
func DistinctNames(before, after []Speaker) []Speaker { return distinctNames(before, after) }

// SeenIn: a term among OCR readings, the same letters or one letter off (seenIn: the image settles an unsure "FGT5" as "FGTS").
func SeenIn(term string, readings []string) bool {
	key := []rune(flat(term))
	if len(key) < 2 {
		return false
	}
	for _, reading := range readings {
		other := []rune(flat(reading))
		if string(other) == string(key) || (min(len(key), len(other)) >= 3 && levenshtein(string(key), string(other)) <= 1) {
			return true
		}
	}
	return false
}
