package generate

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/prompts"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207 ("Transcrição + quadros do vídeo"): the Ata and the notes with the screen read as src/lib/generation/ata.ts reads it (buildAta with
// frames; readVideoScreen; screen-reading.ts, readIndexed; speakers-from-tiles.ts), from the screens already kept (dono, 28/11: "mídia é
// mídia", T211): the photos the recording marked, or the index of the video made when it was kept. No video is decoded here, and there
// is no OCR in the server: a screen's text is what the recording's OCR read.

//go:embed screen_prompts.json
var screenPromptsRaw []byte

type tilePrompts struct {
	Who   string `json:"who"`
	Tiles string `json:"tiles"`
	Among string `json:"among"`
}

func screenPrompts() (tilePrompts, error) {
	var out tilePrompts
	err := json.Unmarshal(screenPromptsRaw, &out)
	return out, err
}

const (
	// MaxLooks are the screens the speech points at that the vision model explains; the marks never count against it.
	maxLooks       = 40
	lookTokens     = 600
	markBeforeS    = 15.0
	looksAtOnce    = 8
	printsAtOnce   = 8
	tilesAtOnce    = 3
	voteFrames     = 7
	longBlockS     = 4.0
	minVotes       = 2
	nearPrintS     = 25.0
	markTokens     = 800
	tileTokens     = 1500
	recorderVoice  = "Quem gravou"
	imageDirectory = "imagens/"
)

// Frames is where the Ata takes the stills of the screen (FrameSource): the photo of the whole screen showing at a moment, or a box of it.
type Frames interface {
	Full(ctx context.Context, at float64) (string, error)
	Crop(ctx context.Context, at float64, box transcribe.Box) (string, error)
}

// ScreenIndex is the index of the screens (ScreenIndex): the size it was found in, the shared area in those pixels, each distinct screen.
type ScreenIndex struct {
	Width   int                       `json:"width"`
	Height  int                       `json:"height"`
	Area    transcribe.Box            `json:"area"`
	Screens []transcribe.MarkedScreen `json:"screens"`
}

// AtaScreen is the screen of the meeting the Ata reads: its stills, the index of its screens and whether the person chose it.
type AtaScreen struct {
	Frames Frames
	Index  ScreenIndex
	// Strict: "Transcrição + quadros do vídeo" (screen: 'required'): what keeps the screen from being read fails before writing (T193).
	Strict bool
	// Separated: the index is the transcription's own ("Usando as telas que a transcrição já separou").
	Separated bool
}

func (s AtaScreen) area() transcribe.Box {
	if s.Index.Area.W > 0 && s.Index.Area.H > 0 {
		return s.Index.Area
	}
	return transcribe.Box{W: s.Index.Width, H: s.Index.Height}
}

// watchedAI counts the looks of a screen the person chose (watchedVision): every look failed, none came back, is the screen not read.
type watchedAI struct {
	AtaAI
	mu         sync.Mutex
	ok, failed int
	first      error
}

func (w *watchedAI) See(ctx context.Context, images []string, prompt string, max int) (string, error) {
	answer, err := w.AtaAI.See(ctx, images, prompt, max)
	w.mu.Lock()
	defer w.mu.Unlock()
	if err == nil {
		w.ok++
	} else if !cancelled(ctx, err) {
		w.failed++
		if w.first == nil {
			w.first = err
		}
	}
	return answer, err
}

func (w *watchedAI) check() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failed > 0 && w.ok == 0 {
		return &transcribe.ScreenUnread{Reason: w.first.Error()}
	}
	return nil
}

var clockParts = regexp.MustCompile(`^\s*[^:]*(:[^:]*)*\s*$`)

func secondsOf(clock string) (float64, bool) {
	if !clockParts.MatchString(clock) {
		return 0, false
	}
	total := 0.0
	for _, part := range strings.Split(strings.TrimSpace(clock), ":") {
		value, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil || math.IsInf(value, 0) {
			return 0, false
		}
		total = total*60 + value
	}
	return total, true
}

// askedMoments are where the speech points at the screen (frames.ts, askedMoments), asked to the Contexto model.
func askedMoments(ctx context.Context, rec transcribe.Recording, ai AtaAI) ([]float64, error) {
	pieces := Chunks(transcribe.TranscriptText(rec.Blocks, rec.Speakers))
	answers, err := pool(pieces, len(pieces), func(piece string, _ int) (string, error) {
		return ai.Text(ctx, "context", prompts.Text("SCREEN_ASKS_PROMPT"), piece, TextOptions{Max: 2000, JSON: true})
	})
	if err != nil {
		return nil, err
	}
	found := map[float64]bool{}
	out := []float64{}
	for _, answer := range answers {
		hours, ok := transcribe.ExtractJSON(answer)["horas"].([]any)
		if !ok {
			continue
		}
		for _, hour := range hours {
			text, ok := hour.(string)
			if !ok {
				continue
			}
			if at, ok := secondsOf(text); ok && !found[at] {
				found[at] = true
				out = append(out, at)
			}
		}
	}
	sort.Float64s(out)
	return out, nil
}

// pointing is where the speech points, asked while the call's tiles are read (askedOf): failing, it is nothing, or with the screen
// chosen the screen not read.
type pointing struct {
	done    chan struct{}
	moments []float64
	failure error
}

func pointAt(ctx context.Context, rec transcribe.Recording, ai AtaAI, strict bool) *pointing {
	p := &pointing{done: make(chan struct{})}
	go func() {
		defer close(p.done)
		moments, err := askedMoments(ctx, rec, ai)
		if err != nil {
			if strict && !cancelled(ctx, err) {
				p.failure = err
			}
			return
		}
		p.moments = moments
	}()
	return p
}

func (p *pointing) wait() []float64 {
	<-p.done
	return p.moments
}

func (p *pointing) check() error {
	<-p.done
	if p.failure != nil {
		return &transcribe.ScreenUnread{Reason: p.failure.Error()}
	}
	return nil
}

func spreadOf[T any](items []T, size int) []T {
	if len(items) <= size {
		return items
	}
	out := make([]T, size)
	for k := range out {
		out[k] = items[k*len(items)/size]
	}
	return out
}

func ocrLines(texts []transcribe.OcrText, sure bool) []string {
	out := []string{}
	for _, item := range texts {
		if (item.Confidence >= transcribe.SureReading) == sure {
			if line := oneLine(item.Text); line != "" {
				out = append(out, line)
			}
		}
	}
	return out
}

func uniqueStrings(items []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, item := range items {
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}

// screenReading is what the screen gave the Ata (ScreenReading): the area, the times read, one group per distinct screen, the exact
// terms and what was on the screen at each mark.
type screenReading struct {
	area   transcribe.Box
	times  []float64
	groups []ScreenGroup
	exact  []string
	marked map[string]string
}

type screenLook struct {
	screens []int
	image   string
	at      float64
	falas   string
	mark    *MarkedMoment
}

// readIndexed reads the distinct screens of the index (readIndexed): their text is the recording's OCR, and the vision model says what a
// screen means where the speech points at it (at most 40) or a mark was made. A screen the OCR did not read (there is none in the server)
// shows what the vision model read on it while transcribing (`read`, the frames of the recording).
func readIndexed(ctx context.Context, screen AtaScreen, read []transcribe.Frame, ai AtaAI, asked *pointing, marks []MarkedMoment, speech func(a, z float64) string, progress func(string)) (screenReading, error) {
	screens := screen.Index.Screens
	box := screen.area()
	showing := func(at float64) int {
		for index, s := range screens {
			if at < s.End || index == len(screens)-1 {
				return index
			}
		}
		return 0
	}
	crop := func(at float64) (string, error) {
		image, err := screen.Frames.Crop(ctx, at, box)
		if err != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		return image, nil
	}
	texts := func(index int) []transcribe.OcrText { return screens[index].Texts }
	readOn := map[int][]string{}
	for _, frame := range read {
		if line := oneLine(frame.Text); line != "" {
			index := showing(frame.At)
			readOn[index] = uniqueStrings(append(readOn[index], line))
		}
	}
	sureOn := func(index int) []string {
		if len(texts(index)) == 0 {
			return readOn[index]
		}
		return ocrLines(texts(index), true)
	}
	type markedScreens struct {
		mark    MarkedMoment
		screens []int
	}
	sorted := append([]MarkedMoment(nil), marks...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At < sorted[j].At })
	marked := []markedScreens{}
	inMarked := map[int]bool{}
	for _, mark := range sorted {
		window := []int{}
		for index, s := range screens {
			if s.At <= mark.At && s.End > mark.At-markBeforeS {
				window = append(window, index)
			}
		}
		if len(window) == 0 {
			window = []int{showing(mark.At)}
		}
		for _, index := range window {
			inMarked[index] = true
		}
		marked = append(marked, markedScreens{mark, window})
	}
	type pointed struct {
		index int
		ats   []float64
	}
	chosen := []pointed{}
	if ai.HasVision() && len(screens) > 0 {
		order := map[int]int{}
		for _, at := range asked.wait() {
			index := showing(at)
			if inMarked[index] {
				continue
			}
			if place, ok := order[index]; ok {
				chosen[place].ats = append(chosen[place].ats, at)
				continue
			}
			order[index] = len(chosen)
			chosen = append(chosen, pointed{index, []float64{at}})
		}
		chosen = spreadOf(chosen, maxLooks)
	}
	if ctx.Err() != nil {
		return screenReading{}, ctx.Err()
	}
	questions := []screenLook{}
	if ai.HasVision() {
		for _, item := range marked {
			mark := item.mark
			questions = append(questions, screenLook{screens: item.screens, at: mark.At, falas: speech(mark.At-markBeforeS-5, mark.At+5), mark: &mark})
		}
		for _, item := range chosen {
			lines := []string{}
			for _, at := range item.ats {
				lines = append(lines, strings.Split(speech(at-5, at+20), "\n")...)
			}
			kept := []string{}
			for _, line := range uniqueStrings(lines) {
				if line != "" {
					kept = append(kept, line)
				}
			}
			questions = append(questions, screenLook{screens: []int{item.index}, at: item.ats[0], falas: strings.Join(kept, "\n")})
		}
	}
	if len(questions) > 0 {
		progress(fmt.Sprintf("Perguntando à IA o sentido da tela (%d momentos)", len(questions)))
	}
	answers, err := pool(questions, looksAtOnce, func(look screenLook, _ int) (Json, error) {
		image, err := crop(look.at)
		if err != nil {
			return nil, err
		}
		if image == "" {
			return nil, nil
		}
		onScreen := []transcribe.OcrText{}
		for _, index := range look.screens {
			onScreen = append(onScreen, texts(index)...)
		}
		nota := ""
		if look.mark != nil {
			said := ""
			if strings.TrimSpace(look.mark.Text) != "" {
				said = " e anotou: «" + oneLine(look.mark.Text) + "»"
			}
			nota = "Quem gravou marcou este momento" + said + ". Diga o que, na tela, corresponde a isso."
		}
		orNothing := func(text, empty string) string {
			if text == "" {
				return empty
			}
			return text
		}
		falas := []rune(look.falas)
		prompt := AtaPrompt("SENTIDO_TELA")
		for _, swap := range [][2]string{
			{"{{minuto}}", mmss(look.at)},
			{"{{exato}}", orNothing(short(strings.Join(ocrLines(onScreen, true), " · "), 900), "(nada)")},
			{"{{duvida}}", orNothing(short(strings.Join(ocrLines(onScreen, false), " · "), 300), "(nada)")},
			{"{{falas}}", orNothing(string(falas[:min(len(falas), 1200)]), "(ninguém falando)")},
			{"{{nota}}", nota},
		} {
			prompt = strings.Replace(prompt, swap[0], swap[1], 1)
		}
		answer, err := ai.See(ctx, []string{image}, prompt, lookTokens)
		if err != nil {
			if cancelled(ctx, err) {
				return nil, err
			}
			return nil, nil
		}
		return JSONIn(answer), nil
	})
	if err != nil {
		return screenReading{}, err
	}
	meaning := map[int]Json{}
	seenAtMark := map[string]string{}
	confirmed := []string{}
	for k, look := range questions {
		got := answers[k]
		if got == nil {
			continue
		}
		said := []string{}
		for _, value := range []any{got["tela"], got["o_que_mostra"]} {
			if line := oneLine(value); line != "" {
				said = append(said, line)
			}
		}
		if look.mark != nil && len(said) > 0 {
			seenAtMark[look.mark.ID] = strings.Join(said, " — ")
		}
		meaning[look.screens[len(look.screens)-1]] = got
		readTerms := []string{}
		for _, index := range look.screens {
			for _, item := range texts(index) {
				readTerms = append(readTerms, transcribe.TermsIn(item.Text)...)
			}
		}
		named, _ := got["termos"].([]any)
		for _, value := range named {
			if term, ok := value.(string); ok && strings.TrimSpace(term) != "" && transcribe.SeenIn(strings.TrimSpace(term), readTerms) {
				confirmed = append(confirmed, strings.TrimSpace(term))
			}
		}
	}
	all := make([][]transcribe.OcrText, len(screens))
	for index := range screens {
		all[index] = texts(index)
	}
	terms := transcribe.VoteTerms(all)
	groups := []ScreenGroup{}
	before := map[string]bool{}
	times := []float64{}
	for index, s := range screens {
		times = append(times, s.At)
		sure := sureOn(index)
		fresh := []string{}
		for _, text := range sure {
			if !before[text] {
				fresh = append(fresh, text)
			}
		}
		before = map[string]bool{}
		for _, text := range sure {
			before[text] = true
		}
		got := meaning[index]
		parts := []string{}
		if got != nil {
			parts = append(parts, oneLine(got["tela"]), oneLine(got["o_que_mostra"]))
			if truthy(got["a_fala_se_refere_a"]) {
				parts = append(parts, "a fala aponta: "+oneLine(got["a_fala_se_refere_a"]))
			}
		}
		if len(fresh) > 0 {
			parts = append(parts, "texto: "+short(strings.Join(fresh, " · "), 400))
		}
		kept := []string{}
		for _, part := range parts {
			if part != "" {
				kept = append(kept, part)
			}
		}
		if len(kept) == 0 {
			continue
		}
		title := oneLine(got["tela"])
		if title == "" && len(sure) > 0 {
			title = sure[0]
		}
		groups = append(groups, ScreenGroup{At: s.At, End: s.End, Ats: []float64{s.At}, Tela: short(title, 60), Resumo: short(oneLine(got["o_que_mostra"]), 140), Text: strings.Join(kept, " · ")})
	}
	for _, item := range marked {
		if _, ok := seenAtMark[item.mark.ID]; ok {
			continue
		}
		sure := []string{}
		for _, index := range item.screens {
			sure = append(sure, sureOn(index)...)
		}
		if len(sure) > 0 {
			seenAtMark[item.mark.ID] = short(strings.Join(uniqueStrings(sure), " · "), 200)
		}
	}
	return screenReading{area: box, times: times, groups: groups, exact: uniqueStrings(append(append([]string{}, terms.Exact...), confirmed...)), marked: seenAtMark}, nil
}

// readScreen is the screen read for the Ata or a note (readScreen with the index already made): no screens, nothing read.
func readScreen(ctx context.Context, screen AtaScreen, read []transcribe.Frame, ai AtaAI, asked *pointing, marks []MarkedMoment, speech func(a, z float64) string, progress func(string)) (screenReading, error) {
	if len(screen.Index.Screens) == 0 {
		return screenReading{area: screen.area(), marked: map[string]string{}}, nil
	}
	if screen.Separated {
		progress("Usando as telas que a transcrição já separou")
	} else {
		progress("Separando as telas diferentes (sem IA)")
	}
	return readIndexed(ctx, screen, read, ai, asked, marks, speech, progress)
}

// --- who speaks, by the call's tiles (speakers-from-tiles.ts) ---

// TileVote is how a voice was named by the tiles: the name, its votes and all the votes of the voice.
type TileVote struct {
	ID    string
	Name  string
	Votes int
	Total int
}

type counted struct {
	name string
	n    int
}

// tally is a count by name in the order the names were first seen (a JavaScript Map).
type tally []counted

func (t *tally) add(name string, n int) {
	for i := range *t {
		if (*t)[i].name == name {
			(*t)[i].n += n
			return
		}
	}
	*t = append(*t, counted{name, n})
}

func (t tally) of(name string) int {
	for _, c := range t {
		if c.name == name {
			return c.n
		}
	}
	return 0
}

func (t tally) ranked() tally {
	out := append(tally(nil), t...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].n > out[j].n })
	return out
}

func (t tally) total() int {
	sum := 0
	for _, c := range t {
		sum += c.n
	}
	return sum
}

var unnamedVoice = regexp.MustCompile(`^Falante \d+$`)

func validName(value any) string {
	name, _ := value.(string)
	name = strings.TrimSpace(name)
	if name == "" || name == "Você" || unnamedVoice.MatchString(name) {
		return ""
	}
	return name
}

func nameKey(name string) string {
	return transcribe.WithoutAccents(strings.ToLower(strings.TrimSpace(name)))
}

func voteBlocks(blocks []transcribe.Block) []transcribe.Block {
	sorted := append([]transcribe.Block(nil), blocks...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].End-sorted[i].Start > sorted[j].End-sorted[j].Start })
	out := []transcribe.Block{}
	for _, b := range sorted {
		if b.End-b.Start >= longBlockS {
			out = append(out, b)
		}
	}
	for _, b := range sorted {
		if b.End-b.Start < longBlockS {
			out = append(out, b)
		}
	}
	return out[:min(len(out), voteFrames)]
}

// speakersFromTiles names the voices by the call's tiles (speakersFromTiles): each voice's longest speeches looked at, the tile with
// its sound lit voted; the microphone keeps the name of who recorded when it is known.
func speakersFromTiles(ctx context.Context, rec transcribe.Recording, frames Frames, ai AtaAI) (transcribe.Recording, []TileVote, []string, error) {
	blocks := rec.Blocks
	if len(blocks) == 0 {
		return rec, nil, nil, nil
	}
	questions, err := screenPrompts()
	if err != nil {
		return rec, nil, nil, err
	}
	ask := func(at float64, prompt string) (map[string]any, error) {
		image, err := frames.Full(ctx, at)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, nil
		}
		answer, err := ai.See(ctx, []string{image}, prompt, tileTokens)
		if err != nil {
			if cancelled(ctx, err) {
				return nil, err
			}
			return nil, nil
		}
		return transcribe.ExtractJSON(answer), nil
	}
	voices := []transcribe.Speaker{}
	for _, speaker := range rec.Speakers {
		for _, b := range blocks {
			if b.Speaker == speaker.ID {
				voices = append(voices, speaker)
				break
			}
		}
	}
	type job struct {
		who bool
		id  string
		at  float64
	}
	jobs := []job{}
	of := func(id string) []transcribe.Block {
		out := []transcribe.Block{}
		for _, b := range blocks {
			if b.Speaker == id {
				out = append(out, b)
			}
		}
		return out
	}
	for _, speaker := range voices {
		for _, b := range voteBlocks(of(speaker.ID)) {
			jobs = append(jobs, job{who: true, id: speaker.ID, at: (b.Start + b.End) / 2})
		}
	}
	clamp := func(index int) int { return min(len(blocks)-1, max(0, index)) }
	tileTimes := []float64{}
	for _, index := range []int{5, len(blocks) / 2, len(blocks) - 5} {
		at := blocks[clamp(index)].Start
		if !containsFloat(tileTimes, at) {
			tileTimes = append(tileTimes, at)
		}
	}
	for _, at := range tileTimes {
		jobs = append(jobs, job{at: at})
	}
	answers, err := pool(jobs, tilesAtOnce, func(j job, _ int) (map[string]any, error) {
		if j.who {
			return ask(j.at, questions.Who)
		}
		return ask(j.at, questions.Tiles)
	})
	if err != nil {
		return rec, nil, nil, err
	}
	counts := map[string]*tally{}
	for _, speaker := range voices {
		counts[speaker.ID] = &tally{}
	}
	tileCount := tally{}
	for k, j := range jobs {
		answer := answers[k]
		if answer == nil {
			continue
		}
		if j.who {
			if name := validName(answer["falando"]); name != "" {
				counts[j.id].add(name, 1)
			}
			continue
		}
		names, _ := answer["quadros"].([]any)
		seen := map[string]bool{}
		for _, value := range names {
			if name := validName(value); name != "" && !seen[name] {
				seen[name] = true
				tileCount.add(name, 1)
			}
		}
	}
	tiles := []string{}
	for _, c := range tileCount.ranked() {
		tiles = append(tiles, c.name)
	}
	votes := []TileVote{}
	for _, speaker := range voices {
		count := *counts[speaker.ID]
		vote := TileVote{ID: speaker.ID, Total: count.total()}
		if ranked := count.ranked(); len(ranked) > 0 {
			vote.Name, vote.Votes = ranked[0].name, ranked[0].n
		}
		votes = append(votes, vote)
	}
	names := map[string]string{}
	for _, speaker := range rec.Speakers {
		names[speaker.ID] = speaker.Name
	}
	taken := []string{}
	isTaken := func(name string) bool { return containsString(taken, name) }
	assigned := map[string]bool{}
	assign := func(id, name string) {
		if !isTaken(name) {
			taken = append(taken, name)
		}
		assigned[id] = true
		names[id] = name
	}
	remote := []TileVote{}
	for _, vote := range votes {
		if vote.ID != microphoneID {
			remote = append(remote, vote)
		}
	}
	var mic *transcribe.Speaker
	for i := range voices {
		if voices[i].ID == microphoneID {
			mic = &voices[i]
		}
	}
	// 0) the microphone already has the real name of who recorded: settled
	if mic != nil && validName(mic.Name) != "" && mic.Name != recorderVoice {
		assign(microphoneID, mic.Name)
	}
	// 1) confident votes: at least 2 and more than half of the voice's votes; more votes win a conflict
	confident := []TileVote{}
	for _, vote := range remote {
		if vote.Votes >= minVotes && float64(vote.Votes) > float64(vote.Total)/2 {
			confident = append(confident, vote)
		}
	}
	sort.SliceStable(confident, func(i, j int) bool { return confident[i].Votes > confident[j].Votes })
	for _, vote := range confident {
		if !isTaken(vote.Name) {
			assign(vote.ID, vote.Name)
		}
	}
	// 2) a voice without a confident vote: its best voted name still free
	for _, vote := range remote {
		if assigned[vote.ID] {
			continue
		}
		for _, c := range counts[vote.ID].ranked() {
			if !isTaken(c.name) {
				assign(vote.ID, c.name)
				break
			}
		}
	}
	lit := tally{}
	for _, speaker := range voices {
		for _, c := range *counts[speaker.ID] {
			lit.add(c.name, c.n)
		}
	}
	free := func() []string {
		out := []string{}
		for _, name := range append(append([]string{}, tiles...), func() []string {
			keys := []string{}
			for _, c := range lit {
				keys = append(keys, c.name)
			}
			return keys
		}()...) {
			if !containsString(out, name) && !isTaken(name) {
				out = append(out, name)
			}
		}
		return out
	}
	byLit := func(names []string, most bool) []string {
		out := append([]string(nil), names...)
		sort.SliceStable(out, func(i, j int) bool {
			if most {
				return lit.of(out[i]) > lit.of(out[j])
			}
			return lit.of(out[i]) < lit.of(out[j])
		})
		return out
	}
	// 3) a voice with no usable vote: the free tile that lit the most
	for _, vote := range remote {
		if assigned[vote.ID] {
			continue
		}
		if pick := byLit(free(), true); len(pick) > 0 {
			assign(vote.ID, pick[0])
		}
	}
	// 4) the microphone: asked among the tiles still free on its own speech, else its clear vote, else the free tile that lit the least
	if mic != nil && !assigned[microphoneID] {
		if candidates := free(); len(candidates) > 1 {
			prompt := strings.ReplaceAll(strings.ReplaceAll(questions.Among, "{{nomes_e}}", strings.Join(candidates, " e ")), "{{nomes_ou}}", strings.Join(candidates, " | "))
			at := []float64{}
			for _, b := range voteBlocks(of(microphoneID)) {
				at = append(at, (b.Start+b.End)/2)
			}
			picked, err := pool(at, tilesAtOnce, func(at float64, _ int) (map[string]any, error) { return ask(at, prompt) })
			if err != nil {
				return rec, nil, nil, err
			}
			among := tally{}
			for _, answer := range picked {
				if answer == nil {
					continue
				}
				if name := validName(answer["falando"]); name != "" && containsString(candidates, name) {
					among.add(name, 1)
				}
			}
			if ranked := among.ranked(); len(ranked) > 0 {
				top := ranked[0]
				if top.n >= minVotes && top.n > among.total()-top.n {
					assign(microphoneID, top.name)
				}
			}
		}
	}
	if mic != nil && !assigned[microphoneID] {
		heard := *counts[microphoneID]
		ranked := heard.ranked()
		own := ""
		for _, c := range ranked {
			if !isTaken(c.name) {
				own = c.name
				break
			}
		}
		name := ""
		if len(ranked) > 0 && !isTaken(ranked[0].name) && ranked[0].n >= minVotes && float64(ranked[0].n) > float64(heard.total())/2 {
			name = ranked[0].name
		} else if least := byLit(free(), false); len(least) > 0 {
			name = least[0]
		} else {
			name = own
		}
		if name != "" {
			assign(microphoneID, name)
		}
	}
	// a voice no tile went to keeps the name the conversation gave it only while no other voice took that name from the tiles (FR-059)
	released := func(speaker transcribe.Speaker) bool {
		if assigned[speaker.ID] {
			return false
		}
		for _, name := range taken {
			if nameKey(name) == nameKey(names[speaker.ID]) {
				return true
			}
		}
		return false
	}
	used := []string{}
	for _, speaker := range rec.Speakers {
		used = append(used, names[speaker.ID])
	}
	label := func() string {
		for number := 1; ; number++ {
			candidate := fmt.Sprintf("Falante %d", number)
			clash := false
			for _, name := range used {
				if nameKey(name) == nameKey(candidate) {
					clash = true
				}
			}
			if !clash {
				used = append(used, candidate)
				return candidate
			}
		}
	}
	speakers := make([]transcribe.Speaker, len(rec.Speakers))
	for i, speaker := range rec.Speakers {
		name := names[speaker.ID]
		if released(speaker) {
			name = label()
		}
		if name == speaker.Name {
			speakers[i] = speaker
		} else {
			speakers[i] = transcribe.Speaker{ID: speaker.ID, Name: name}
		}
	}
	out := rec
	out.Speakers = transcribe.DistinctNames(rec.Speakers, speakers)
	return out, votes, tiles, nil
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func containsFloat(list []float64, value float64) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// --- the prints (ata.ts, makePrints) ---

func makePrints(ctx context.Context, requests []PrintRequest, screen AtaScreen, ai AtaAI, area transcribe.Box, readTimes []float64) (map[string]AtaImage, error) {
	made := map[string]AtaImage{}
	if !ai.HasVision() {
		return made, nil
	}
	var mu sync.Mutex
	_, err := pool(requests, printsAtOnce, func(request PrintRequest, _ int) (struct{}, error) {
		near := []float64{}
		for _, at := range readTimes {
			if math.Abs(at-request.At) <= nearPrintS && at != request.At {
				near = append(near, at)
			}
		}
		sort.SliceStable(near, func(i, j int) bool { return math.Abs(near[i]-request.At) < math.Abs(near[j]-request.At) })
		for _, at := range append([]float64{request.At}, near[:min(2, len(near))]...) {
			shot, err := screen.Frames.Crop(ctx, at, area)
			if err != nil {
				if ctx.Err() != nil {
					return struct{}{}, ctx.Err()
				}
				continue
			}
			answer, err := ai.See(ctx, []string{shot}, strings.Replace(AtaPrompt("MARCAR"), "{{marcar}}", request.Marcar, 1), markTokens)
			if err != nil {
				if cancelled(ctx, err) {
					return struct{}{}, err
				}
				answer = ""
			}
			got := JSONIn(answer)
			marks := []Mark{}
			for _, item := range listOfJSON(got["itens"]) {
				box, ok := item["caixa"].([]any)
				if !ok || len(box) != 4 {
					continue
				}
				numbers := []float64{}
				for _, value := range box {
					if n, ok := value.(float64); ok {
						numbers = append(numbers, n)
					}
				}
				if len(numbers) != 4 {
					continue
				}
				rotulo := ""
				if item["rotulo"] != nil {
					rotulo = jsText(item["rotulo"])
				}
				marks = append(marks, Mark{Box: numbers, Label: rotulo})
			}
			if found, ok := got["achou"].(bool); (ok && !found) || len(marks) == 0 {
				continue
			}
			print, err := RenderPrint(shot, marks, "▸ "+mmss(at)+" · "+request.Legenda)
			if err != nil {
				continue
			}
			mu.Lock()
			made[request.Name] = AtaImage{Name: request.Name, DataURL: print}
			mu.Unlock()
			break
		}
		return struct{}{}, nil
	})
	return made, err
}

// placePrints puts each print made where its part asked for it ("![legenda](imagens/NAME)"); a print not made leaves no trace.
func placePrints(markdown string, requests []PrintRequest, images map[string]AtaImage) string {
	legend := map[string]string{}
	for _, request := range requests {
		legend[request.Name] = request.Legenda
	}
	return imageMark.ReplaceAllStringFunc(markdown, func(all string) string {
		name := imageMark.FindStringSubmatch(all)[1]
		if _, ok := images[name]; !ok {
			return ""
		}
		lead := ""
		if strings.HasPrefix(all, " ") {
			lead = " "
		}
		return lead + "![" + strings.NewReplacer("[", "", "]", "").Replace(legend[name]) + "](" + imageDirectory + name + ")"
	})
}

// usedImages are the prints the Ata points at, in the order made.
func usedImages(markdown string, requests []PrintRequest, images map[string]AtaImage) []AtaImage {
	out := []AtaImage{}
	for _, request := range requests {
		if image, ok := images[request.Name]; ok && strings.Contains(markdown, imageDirectory+image.Name) {
			out = append(out, image)
		}
	}
	return out
}

// --- the screen in the Ata (buildAta) and in a note (readVideoScreen) ---

// ataScreenRead is what buildAta has of the screen once it was read: the AI watched, the voices named, the reading, the crops for the
// tasks and the prints.
type ataScreenRead struct {
	ai        AtaAI
	recording transcribe.Recording
	renamed   bool
	reading   screenReading
	look      LookFn
}

// readAtaScreen is the start of buildAta with frames: where the speech points asked while the tiles are read, who speaks by the tiles,
// the screen read, and (strict) the screen not read failing the Ata before anything is written.
func readAtaScreen(ctx context.Context, request AtaRequest, ai AtaAI, progress func(string), run func(string, func() error) error) (ataScreenRead, error) {
	screen := *request.Screen
	var watch *watchedAI
	if screen.Strict {
		watch = &watchedAI{AtaAI: ai}
		ai = watch
	}
	looks := ai.HasVision()
	asked := &pointing{done: make(chan struct{})}
	if looks {
		asked = pointAt(ctx, request.Recording, ai, screen.Strict)
	} else {
		close(asked.done)
	}
	out := ataScreenRead{ai: ai, recording: request.Recording}
	if looks {
		progress("Vendo quem fala pelos quadros da chamada")
		var named transcribe.Recording
		var votes []TileVote
		var tiles []string
		var tilesErr error
		if err := run("Quem fala (quadros da chamada)", func() error {
			named, votes, tiles, tilesErr = speakersFromTiles(ctx, request.Recording, screen.Frames, ai)
			return nil
		}); err != nil {
			return out, err
		}
		if tilesErr != nil && ctx.Err() != nil {
			return out, ctx.Err()
		}
		if tilesErr == nil && len(named.Blocks) > 0 {
			out.recording = named
			for i := range named.Speakers {
				if i >= len(request.Recording.Speakers) || named.Speakers[i] != request.Recording.Speakers[i] {
					out.renamed = true
				}
			}
			said := []string{}
			for _, vote := range votes {
				name := vote.Name
				if name == "" {
					name = "?"
				}
				said = append(said, fmt.Sprintf("%s → %s (%d/%d)", vote.ID, name, vote.Votes, vote.Total))
			}
			progress("Quem fala: " + strings.Join(said, ", ") + "; quadros: " + strings.Join(tiles, ", "))
		}
	}
	spoken := MeetingMaterial(documentNames(out.recording), request.StartedAt, nil, "")
	if err := run("Ler a tela compartilhada", func() (err error) {
		out.reading, err = readScreen(ctx, screen, request.Recording.Frames, ai, asked, request.Marks, spoken.FalasEntre, progress)
		return
	}); err != nil {
		return out, err
	}
	if screen.Strict {
		if err := asked.check(); err != nil {
			return out, err
		}
		if err := watch.check(); err != nil {
			return out, err
		}
	}
	// the exact terms the transcription kept count too: the server has no OCR for the screens left without text
	out.reading.exact = uniqueStrings(append(out.reading.exact, request.ExactTerms...))
	if looks {
		area := screen.area()
		out.look = func(ctx context.Context, at float64) string {
			image, _ := screen.Frames.Crop(ctx, at, area)
			return image
		}
	}
	return out, nil
}

// ReadVideoScreen is the screen of a video read the way the Ata reads it, as text for an Aula or an Explicação written from the
// transcription (readVideoScreen): "" when nothing could be read; strict, the vision or the Contexto AI going down fails it saying why.
func ReadVideoScreen(ctx context.Context, rec transcribe.Recording, screen AtaScreen, ai AtaAI, progress func(string), startedAt time.Time) (string, error) {
	if progress == nil {
		progress = func(string) {}
	}
	var watch *watchedAI
	if screen.Strict {
		watch = &watchedAI{AtaAI: ai}
		ai = watch
	}
	asked := &pointing{done: make(chan struct{})}
	if ai.HasVision() {
		asked = pointAt(ctx, rec, ai, screen.Strict)
	} else {
		close(asked.done)
	}
	var marks []MarkedMoment
	_ = json.Unmarshal(rec.Marks, &marks)
	names := documentNames(rec)
	spoken := MeetingMaterial(names, startedAt, nil, "")
	progress("Lendo a tela do vídeo pelos quadros")
	read, err := readScreen(ctx, screen, rec.Frames, ai, asked, marks, spoken.FalasEntre, progress)
	if err != nil {
		return "", err
	}
	if screen.Strict {
		if err := asked.check(); err != nil {
			return "", err
		}
		if err := watch.check(); err != nil {
			return "", err
		}
	}
	return strings.TrimSpace(MeetingMaterial(names, startedAt, read.groups, "").Tela), nil
}
