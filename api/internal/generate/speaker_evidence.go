package generate

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// Spec 010 US2 (FR-023): deterministic zero-AI speaker resolution & truncated tile deduplication.

var (
	ellipsisSuffixRe = regexp.MustCompile(`(?:\.{2,}|…)+\s*$`)
	vocativeLeadRe   = regexp.MustCompile(`(?i)(?:^|[\s,;.!?])(?:ô|o|oi|ei|olá|ola|fala|viu|né|ne|valeu|obrigad[oa]|desculpa|com licença|peraí|espera)\s*,?\s+([A-Za-zÀ-ÖØ-öø-ÿ]{3,20})\b`)
	vocativeTailRe   = regexp.MustCompile(`(?i)(?:não é não|nao e nao|né|ne|certo|beleza|tudo bem|pode ser|concorda|viu|entendeu)?\s*,\s*([A-Za-zÀ-ÖØ-öø-ÿ]{3,20})[!?.\s]*$`)
	vocativeStartRe  = regexp.MustCompile(`(?i)^\s*([A-Za-zÀ-ÖØ-öø-ÿ]{3,20})\s*,\s+\S`)
)

// NormalizeTileLabel trims whitespace and trailing ellipsis ("...", "…") caused by call UI truncation.
func NormalizeTileLabel(name string) string {
	s := strings.TrimSpace(name)
	s = ellipsisSuffixRe.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), " ")
	return s
}

func isTruncatedLabel(name string) bool {
	s := strings.TrimSpace(name)
	return strings.HasSuffix(s, "...") || strings.HasSuffix(s, "…")
}

// SamePersonName reports whether two speaker/tile labels refer to the same person,
// handling UI truncation such as "Samila Xavier | Consultar Sol..." vs "Samila Xavier | Consultar Soluções Empresariais".
func SamePersonName(a, b string) bool {
	na := plainOf(NormalizeTileLabel(a))
	nb := plainOf(NormalizeTileLabel(b))
	if na == "" || nb == "" {
		return false
	}
	if na == nb {
		return true
	}
	short, long := na, nb
	if len([]rune(short)) > len([]rune(long)) {
		short, long = long, short
	}
	// Prefix match of at least 10 runes (covers truncated "Nome Sobrenome | Empresa...")
	if len([]rune(short)) >= 10 && strings.HasPrefix(long, short) {
		return true
	}
	// First name + surname/second token match before any "|" or "-" separator
	baseA := strings.Fields(strings.Split(na, "|")[0])
	baseB := strings.Fields(strings.Split(nb, "|")[0])
	if len(baseA) >= 2 && len(baseB) >= 2 && baseA[0] == baseB[0] && baseA[1] == baseB[1] {
		return true
	}
	// Single first-name match only when one label is purely that first name and the other starts with it + space
	if len(baseA) == 1 && len(baseB) >= 2 && baseA[0] == baseB[0] && len([]rune(baseA[0])) >= 4 {
		return true
	}
	if len(baseB) == 1 && len(baseA) >= 2 && baseA[0] == baseB[0] && len([]rune(baseB[0])) >= 4 {
		return true
	}
	return false
}

// CanonicalPersonName picks the richer, non-truncated label when two labels represent the same person.
func CanonicalPersonName(a, b string) string {
	ta, tb := strings.TrimSpace(a), strings.TrimSpace(b)
	if ta == "" {
		return tb
	}
	if tb == "" {
		return ta
	}
	truncA, truncB := isTruncatedLabel(ta), isTruncatedLabel(tb)
	if truncA && !truncB {
		return tb
	}
	if truncB && !truncA {
		return ta
	}
	if len([]rune(tb)) > len([]rune(ta)) {
		return tb
	}
	return ta
}

// canonicalizeTileVotes merges truncated tile name variants into their canonical longer name across tallies.
func canonicalizeTileVotes(counts map[string]*tally, tileCount *tally) {
	canonical := []string{}
	addCandidate := func(name string) {
		for i, existing := range canonical {
			if SamePersonName(existing, name) {
				canonical[i] = CanonicalPersonName(existing, name)
				return
			}
		}
		canonical = append(canonical, strings.TrimSpace(name))
	}
	for _, c := range *tileCount {
		addCandidate(c.name)
	}
	for _, t := range counts {
		for _, c := range *t {
			addCandidate(c.name)
		}
	}
	resolve := func(name string) string {
		for _, canon := range canonical {
			if SamePersonName(canon, name) {
				return canon
			}
		}
		return strings.TrimSpace(name)
	}
	mergeTally := func(t *tally) {
		merged := tally{}
		for _, c := range *t {
			merged.add(resolve(c.name), c.n)
		}
		*t = merged
	}
	mergeTally(tileCount)
	for _, t := range counts {
		mergeTally(t)
	}
}

func firstNamePlain(full string) string {
	base := strings.Split(NormalizeTileLabel(full), "|")[0]
	fields := strings.Fields(plainOf(base))
	if len(fields) == 0 {
		return ""
	}
	if fields[0] == "falante" || fields[0] == "participante" || fields[0] == "voce" {
		return ""
	}
	return fields[0]
}

func extractVocatives(text string, knownByFirst map[string]string) []string {
	found := []string{}
	seen := map[string]bool{}
	check := func(raw string) {
		p := plainOf(raw)
		if canon, ok := knownByFirst[p]; ok && !seen[canon] {
			seen[canon] = true
			found = append(found, canon)
		}
	}
	for _, m := range vocativeLeadRe.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 {
			check(m[1])
		}
	}
	for _, m := range vocativeTailRe.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 {
			check(m[1])
		}
	}
	if m := vocativeStartRe.FindStringSubmatch(text); len(m) > 1 {
		check(m[1])
	}
	return found
}

// ResolveSpeakersByVocatives cross-checks who is addressed by name ("Ei Regy", "Não é não, Samila!?")
// against who responds within 8 seconds, correcting misassigned/shared call labels deterministically (cost = 0).
func ResolveSpeakersByVocatives(rec transcribe.Recording, knownNames []string) (transcribe.Recording, []string) {
	if len(rec.Blocks) == 0 || len(rec.Speakers) == 0 {
		return rec, nil
	}
	knownByFirst := map[string]string{}
	addKnown := func(name string) {
		fn := firstNamePlain(name)
		if len([]rune(fn)) < 3 {
			return
		}
		if cur, ok := knownByFirst[fn]; ok {
			knownByFirst[fn] = CanonicalPersonName(cur, name)
		} else {
			knownByFirst[fn] = strings.TrimSpace(name)
		}
	}
	for _, s := range rec.Speakers {
		addKnown(s.Name)
	}
	for _, n := range knownNames {
		addKnown(n)
	}
	if len(knownByFirst) == 0 {
		return rec, nil
	}

	pos := map[string]map[string]int{} // speakerID -> canonicalName -> positive reply score
	neg := map[string]map[string]int{} // speakerID -> canonicalName -> self-addressed-other exclusion score
	inc := func(m map[string]map[string]int, spk, name string) {
		if m[spk] == nil {
			m[spk] = map[string]int{}
		}
		m[spk][name]++
	}

	for i, blk := range rec.Blocks {
		if blk.Speaker == "" {
			continue
		}
		vocs := extractVocatives(blk.Text, knownByFirst)
		if len(vocs) == 0 {
			continue
		}
		for _, target := range vocs {
			// Speaker addressing target means speaker is NOT target
			inc(neg, blk.Speaker, target)
			// Next different speaker replying within 8s is strong positive evidence for target
			if i+1 < len(rec.Blocks) {
				next := rec.Blocks[i+1]
				gap := next.Start - blk.End
				if next.Speaker != "" && next.Speaker != blk.Speaker && gap >= -2 && gap <= 8 {
					inc(pos, next.Speaker, target)
				}
			}
		}
	}

	out := rec
	out.Speakers = append([]transcribe.Speaker(nil), rec.Speakers...)
	notes := []string{}

	// Map already strongly confirmed names to avoid duplicates
	claimed := map[string]string{}
	for _, s := range out.Speakers {
		fn := firstNamePlain(s.Name)
		if fn == "" {
			continue
		}
		canon := knownByFirst[fn]
		if pos[s.ID][canon] >= 2 && neg[s.ID][canon] == 0 {
			claimed[canon] = s.ID
		}
	}

	for i := range out.Speakers {
		s := &out.Speakers[i]
		bestName, bestScore := "", 0
		secondScore := 0
		for name, sc := range pos[s.ID] {
			if sc > bestScore {
				secondScore = bestScore
				bestName, bestScore = name, sc
			} else if sc > secondScore {
				secondScore = sc
			}
		}
		if bestName == "" {
			continue
		}
		if SamePersonName(s.Name, bestName) {
			continue
		}
		curCanon := ""
		if fn := firstNamePlain(s.Name); fn != "" {
			curCanon = knownByFirst[fn]
		}
		negCur := 0
		if curCanon != "" {
			negCur = neg[s.ID][curCanon]
		}
		// Strong contradiction: speaker responded >=2 times to bestName (or >=1 with explicit negative against current label)
		if (bestScore >= 2 || (bestScore >= 1 && negCur >= 1)) && bestScore > secondScore && neg[s.ID][bestName] == 0 {
			if owner, taken := claimed[bestName]; !taken || owner == s.ID {
				oldName := s.Name
				s.Name = bestName
				claimed[bestName] = s.ID
				notes = append(notes, fmt.Sprintf("Rótulo %q corrigido para %q por evidência de vocativo/resposta na fala.", oldName, bestName))
				continue
			}
		}
		if bestScore >= 1 {
			notes = append(notes, fmt.Sprintf("Atenção: o rótulo %q tem falas em que o interlocutor chama %q — use evidência da fala ou escreva \"dono a confirmar\".", s.Name, bestName))
		}
	}

	return out, notes
}
