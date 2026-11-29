package generate

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/prompts"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207 ("Transcrição + quadros do vídeo"): the Ata and the notes with the screen read as src/lib/generation/ata.ts reads it (buildAta with
// frames, readVideoScreen): who speaks by the call's tiles, the meaning of the screens where the speech points or a mark was made, the
// prints with their marks; from the screens already kept, never the video (T211).

func photoOf(t *testing.T, fill color.RGBA, width, height int) string {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < len(picture.Pix); i += 4 {
		picture.Pix[i], picture.Pix[i+1], picture.Pix[i+2], picture.Pix[i+3] = fill.R, fill.G, fill.B, 255
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, picture, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(out.Bytes())
}

func decodedOf(t *testing.T, url string) image.Image {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(url, "data:image/jpeg;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	picture, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return picture
}

// keptFrames are the photos of the screens kept (1280 px wide, as the recording and the index keep them): the screen showing at a moment.
type keptFrames struct {
	t      *testing.T
	index  ScreenIndex
	photos []string
	mu     sync.Mutex
	asked  []float64
}

func (k *keptFrames) at(at float64) string {
	found := 0
	for n, screen := range k.index.Screens {
		if screen.At <= at {
			found = n
		}
	}
	k.mu.Lock()
	k.asked = append(k.asked, at)
	k.mu.Unlock()
	return k.photos[found]
}

func (k *keptFrames) Full(_ context.Context, at float64) (string, error) { return k.at(at), nil }
func (k *keptFrames) Crop(_ context.Context, at float64, box transcribe.Box) (string, error) {
	return CropPhoto(k.at(at), box, k.index.Width, k.index.Height)
}

// seeingAta is the AI of the Ata with a vision model: the text passes as fakeAta answers them, the looks by their question.
type seeingAta struct {
	fakeAta
	see    func(prompt string) (string, error)
	looked sync.Map
}

func (f *seeingAta) HasVision() bool { return true }
func (f *seeingAta) See(_ context.Context, images []string, prompt string, _ int) (string, error) {
	f.looked.Store(prompt[:min(60, len(prompt))], len(images))
	return f.see(prompt)
}

func ataAnswers(system, user string) string {
	switch {
	case system == prompts.Text("SCREEN_ASKS_PROMPT"):
		return `{"horas": ["00:10"]}`
	case strings.HasPrefix(system, AtaPrompt("ENTENDER")[:40]):
		return `{"assunto": "Orçamento", "contexto": "Revisão do orçamento.", "pessoas": [], "glossario": []}`
	case strings.HasPrefix(system, AtaPrompt("ESTADO_FINAL")[:40]):
		return `{"assuntos": []}`
	case strings.HasPrefix(system, AtaPrompt("BASE")[:40]):
		return "# Orçamento\n\n## Pontos\n\n- A planilha do orçamento fecha na sexta [▸ 00:15]\n\n{{print 00:16 | a coluna de sexta}}"
	}
	return "{}"
}

func screenAnswers(prompt string) (string, error) {
	tiles, _ := screenPrompts()
	switch {
	case prompt == tiles.Who:
		return `{"falando": "Bruno Costa", "pista": "ondinha", "compartilhando": "", "participantes": ["Bruno Costa", "Natália"]}`, nil
	case prompt == tiles.Tiles:
		return `{"quadros": ["Bruno Costa", "Natália"]}`, nil
	case strings.HasPrefix(prompt, AtaPrompt("SENTIDO_TELA")[:30]):
		return `{"tela": "Planilha do orçamento", "o_que_mostra": "a coluna de sexta", "a_fala_se_refere_a": "o prazo", "termos": []}`, nil
	case strings.HasPrefix(prompt, AtaPrompt("MARCAR")[:30]):
		return `{"achou": true, "itens": [{"caixa": [100, 120, 500, 400], "rotulo": "Sexta"}]}`, nil
	}
	return "{}", nil
}

func meetingScreen(t *testing.T) *keptFrames {
	index := ScreenIndex{Width: 1920, Height: 1080, Area: transcribe.Box{X: 0, Y: 0, W: 1920, H: 1080}, Screens: []transcribe.MarkedScreen{
		{At: 0, End: 12, Texts: []transcribe.OcrText{{Text: "Projeto Atlas", Confidence: 0.96}}},
		{At: 12, End: 20, Texts: []transcribe.OcrText{{Text: "planilha", Confidence: 0.5}}},
	}}
	return &keptFrames{t: t, index: index, photos: []string{photoOf(t, color.RGBA{230, 230, 230, 255}, 1280, 720), photoOf(t, color.RGBA{40, 90, 200, 255}, 1280, 720)}}
}

func TestTheAtaWithTheScreenNamesTheVoicesReadsTheScreenAndPlacesThePrints(t *testing.T) {
	frames := meetingScreen(t)
	ai := &seeingAta{fakeAta: fakeAta{asked: map[string]string{}, answer: ataAnswers}, see: screenAnswers}
	done, err := BuildAta(context.Background(), AtaRequest{Recording: meeting(), Parts: []string{"resumo"}, StartedAt: time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC),
		Marks: []MarkedMoment{{ID: "m1", At: 16, Kind: "note", Text: "prazo"}}, Screen: &AtaScreen{Frames: frames, Index: frames.index, Strict: true}}, ai)
	if err != nil {
		t.Fatal(err)
	}
	// who speaks, by the call's tiles: the voice "Falante 1" is Bruno Costa; the microphone keeps the name of who recorded
	if done.Recording.Speakers[0].Name != "Bruno Costa" || done.Recording.Speakers[1].Name != "Natália" || !done.Renamed {
		t.Fatalf("speakers %+v", done.Recording.Speakers)
	}
	md := done.Markdown
	for _, want := range []string{
		"> Participantes: Bruno Costa e Natália (gravou).",
		"![a coluna de sexta](imagens/resumo-1.jpg)",
		"- [▸ 00:16](#t=16) **prazo** · Na tela: Planilha do orçamento — a coluna de sexta · Falando:",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("missing %q in\n%s", want, md)
		}
	}
	if len(done.Images) != 1 || done.Images[0].Name != "resumo-1.jpg" {
		t.Fatalf("images %+v", done.Images)
	}
	if print := decodedOf(t, done.Images[0].DataURL); print.Bounds().Dx() != 1280 || print.Bounds().Dy() <= 720 {
		t.Fatalf("print %v", print.Bounds())
	}
	// the screen read goes to every part: the meaning where the mark was made, the sure text of the other screen
	var written string
	for key, user := range ai.asked {
		if strings.HasPrefix(key, "write|") {
			written = user
		}
	}
	for _, want := range []string{"LEITURA DA TELA:\n00:00–00:12 | texto: Projeto Atlas\n00:12–00:20 | Planilha do orçamento · a coluna de sexta · a fala aponta: o prazo", "TERMOS EXATOS DA TELA (lidos no computador com certeza; esta é a grafia certa): Projeto Atlas"} {
		if !strings.Contains(written, want) {
			t.Fatalf("missing %q in\n%s", want, written)
		}
	}
}

func TestTheScreenChosenThatTheVisionCannotReadFailsTheAtaBeforeWriting(t *testing.T) {
	frames := meetingScreen(t)
	ai := &seeingAta{fakeAta: fakeAta{asked: map[string]string{}, answer: ataAnswers}, see: func(string) (string, error) {
		return "", errors.New("o modelo de visão recusou o pedido (400)")
	}}
	_, err := BuildAta(context.Background(), AtaRequest{Recording: meeting(), Parts: []string{"resumo"}, StartedAt: time.Now(), Screen: &AtaScreen{Frames: frames, Index: frames.index, Strict: true}}, ai)
	var unread *transcribe.ScreenUnread
	if !errors.As(err, &unread) || err.Error() != "A tela não foi lida: o modelo de visão recusou o pedido (400)" {
		t.Fatalf("err %v", err)
	}
	for key := range ai.asked {
		if strings.HasPrefix(key, "write|") {
			t.Fatalf("written: %s", key)
		}
	}
}

func TestTheScreenOfAVideoIsReadAsTextForANote(t *testing.T) {
	frames := meetingScreen(t)
	ai := &seeingAta{fakeAta: fakeAta{asked: map[string]string{}, answer: ataAnswers}, see: screenAnswers}
	rec := meeting()
	rec.Marks = []byte(`[{"id": "m1", "at": 16, "kind": "note", "text": "prazo"}]`)
	screen, err := ReadVideoScreen(context.Background(), rec, AtaScreen{Frames: frames, Index: frames.index, Strict: true}, ai, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if screen != "00:00–00:12 | texto: Projeto Atlas\n00:12–00:20 | Planilha do orçamento · a coluna de sexta · a fala aponta: o prazo" {
		t.Fatalf("screen %q", screen)
	}
}

// a screen without OCR is read in full with LER_TELA when vision is available, and falls back to what transcription read on it when vision returns nothing;
// terms from transcription still go to the glossary.
func TestAScreenWithoutOCRShowsWhatTheTranscriptionReadOnIt(t *testing.T) {
	frames := meetingScreen(t)
	for n := range frames.index.Screens {
		frames.index.Screens[n].Texts = nil
	}
	ai := &seeingAta{fakeAta: fakeAta{asked: map[string]string{}, answer: ataAnswers}, see: func(prompt string) (string, error) {
		if strings.HasPrefix(prompt, AtaPrompt("LER_TELA")[:30]) {
			return `{"vazio": true}`, nil
		}
		return screenAnswers(prompt)
	}}
	rec := meeting()
	rec.Frames = []transcribe.Frame{{At: 3, Text: "Cronograma do\nProjeto Atlas"}}
	_, err := BuildAta(context.Background(), AtaRequest{Recording: rec, Parts: []string{"resumo"}, StartedAt: time.Now(), ExactTerms: []string{"Projeto Atlas"},
		Marks: []MarkedMoment{{ID: "m1", At: 19, Kind: "note", Text: "prazo"}, {ID: "m2", At: 2, Kind: "note", Text: "cronograma"}}, Screen: &AtaScreen{Frames: frames, Index: frames.index}}, ai)
	if err != nil {
		t.Fatal(err)
	}
	var written string
	for key, user := range ai.asked {
		if strings.HasPrefix(key, "write|") {
			written = user
		}
	}
	for _, want := range []string{"00:00–00:12 | texto: Cronograma do Projeto Atlas\n", "TERMOS EXATOS DA TELA (lidos no computador com certeza; esta é a grafia certa): Projeto Atlas"} {
		if !strings.Contains(written, want) {
			t.Fatalf("missing %q in\n%s", want, written)
		}
	}
}

func TestAPrintHasItsMarkedBoxAndTheCaptionBelow(t *testing.T) {
	print, err := RenderPrint(photoOf(t, color.RGBA{240, 240, 240, 255}, 640, 360), []Mark{{Box: []float64{250, 250, 750, 750}, Label: "Coluna de sexta"}}, "▸ 00:16 · a coluna de sexta")
	if err != nil {
		t.Fatal(err)
	}
	picture := decodedOf(t, print)
	if picture.Bounds().Dx() != 1280 || picture.Bounds().Dy() != 720+70 {
		t.Fatalf("size %v", picture.Bounds())
	}
	red := func(x, y int) bool {
		r, g, b, _ := picture.At(x, y).RGBA()
		return r>>8 > 200 && g>>8 < 90 && b>>8 < 90
	}
	// the box from 25% to 75% of the picture: its red edge, and the picture as it was inside it
	if !red(320, 360) || !red(960, 300) || red(640, 360) == true {
		t.Fatal("the box is not where it was asked")
	}
	// the caption bar, dark, with light letters in it
	dark, light := 0, 0
	for x := 0; x < 1280; x++ {
		for y := 725; y < 785; y++ {
			r, _, _, _ := picture.At(x, y).RGBA()
			if r>>8 < 60 {
				dark++
			} else if r>>8 > 180 {
				light++
			}
		}
	}
	if dark < 1280*50 || light < 100 {
		t.Fatalf("caption bar: %d dark, %d light", dark, light)
	}
}

// with the screen chosen, the Contexto AI going down is the screen not read (T193); without it chosen, the Ata goes on
func TestTheContextoGoingDownFailsTheScreenChosenOnly(t *testing.T) {
	for _, strict := range []bool{true, false} {
		frames := meetingScreen(t)
		ai := &seeingAta{fakeAta: fakeAta{asked: map[string]string{}, answer: ataAnswers}, see: screenAnswers}
		down := &contextDown{ai}
		done, err := BuildAta(context.Background(), AtaRequest{Recording: meeting(), Parts: []string{"resumo"}, StartedAt: time.Now(), Screen: &AtaScreen{Frames: frames, Index: frames.index, Strict: strict}}, down)
		var unread *transcribe.ScreenUnread
		if strict && (!errors.As(err, &unread) || err.Error() != "A tela não foi lida: o modelo do Contexto caiu") {
			t.Fatalf("err %v", err)
		}
		if !strict && (err != nil || !strings.Contains(done.Markdown, "imagens/resumo-1.jpg")) {
			t.Fatalf("err %v\n%s", err, done.Markdown)
		}
	}
}

// contextDown refuses to say where the speech points at the screen.
type contextDown struct{ *seeingAta }

func (c *contextDown) Text(ctx context.Context, pass, system, user string, o TextOptions) (string, error) {
	if system == prompts.Text("SCREEN_ASKS_PROMPT") {
		return "", errors.New("o modelo do Contexto caiu")
	}
	return c.seeingAta.Text(ctx, pass, system, user, o)
}

func TestACropIsTheBoxOfTheVideoInThePhoto(t *testing.T) {
	photo := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 0; y < 720; y++ {
		for x := 0; x < 1280; x++ {
			ink := color.RGBA{250, 250, 250, 255}
			if x >= 640 {
				ink = color.RGBA{20, 20, 200, 255}
			}
			photo.SetRGBA(x, y, ink)
		}
	}
	url, err := jpegOf(photo)
	if err != nil {
		t.Fatal(err)
	}
	// the right half of a 1920×1080 video
	half, err := CropPhoto(url, transcribe.Box{X: 960, Y: 0, W: 960, H: 1080}, 1920, 1080)
	if err != nil {
		t.Fatal(err)
	}
	crop := decodedOf(t, half)
	if crop.Bounds().Dx() != 640 || crop.Bounds().Dy() != 720 {
		t.Fatalf("crop %v", crop.Bounds())
	}
	for _, x := range []int{8, 320, 630} {
		if r, _, b, _ := crop.At(x, 300).RGBA(); r>>8 > 60 || b>>8 < 150 {
			t.Fatalf("at %d: %d %d", x, r>>8, b>>8)
		}
	}
	// the whole screen is the photo itself
	if whole, err := CropPhoto(url, transcribe.Box{W: 1920, H: 1080}, 1920, 1080); err != nil || whole != url {
		t.Fatalf("whole %v", err)
	}
	mean, spread, err := PhotoGray(photoOf(t, color.RGBA{15, 15, 15, 255}, 320, 180))
	if err != nil || mean > 24 || spread > 4 {
		t.Fatalf("gray %v %v %v", mean, spread, err)
	}
}

func TestScreensWithoutOCRAreReadInFullWithLerTelaAndKeepTerms(t *testing.T) {
	index := ScreenIndex{
		Width: 1920, Height: 1080,
		Area: transcribe.Box{X: 100, Y: 100, W: 1600, H: 800},
		Screens: []transcribe.MarkedScreen{
			{At: 0, End: 10},  // NOT pointed to by askedMoments ("00:15"), NO OCR
			{At: 10, End: 20}, // pointed to by askedMoments ("00:15"), NO OCR
		},
	}
	frames := &keptFrames{t: t, index: index, photos: []string{
		photoOf(t, color.RGBA{230, 230, 230, 255}, 1280, 720),
		photoOf(t, color.RGBA{40, 90, 200, 255}, 1280, 720),
	}}
	sentidoCalled := false
	lerTelaCalls := 0
	var mu sync.Mutex
	ai := &seeingAta{
		fakeAta: fakeAta{asked: map[string]string{}, answer: func(system, user string) string {
			if system == prompts.Text("SCREEN_ASKS_PROMPT") {
				return `{"horas": ["00:15"]}`
			}
			return ataAnswers(system, user)
		}},
		see: func(prompt string) (string, error) {
			tiles, _ := screenPrompts()
			switch {
			case prompt == tiles.Who:
				return `{"falando": "Bruno Costa"}`, nil
			case prompt == tiles.Tiles:
				return `{"quadros": ["Bruno Costa", "Natália"]}`, nil
			case strings.HasPrefix(prompt, AtaPrompt("SENTIDO_TELA")[:30]):
				mu.Lock()
				sentidoCalled = true
				mu.Unlock()
				return `{"tela": "curta", "o_que_mostra": "resumo vago"}`, nil
			case strings.HasPrefix(prompt, AtaPrompt("LER_TELA")[:30]):
				mu.Lock()
				lerTelaCalls++
				n := lerTelaCalls
				mu.Unlock()
				if n == 1 {
					return `{"programa": "Jira", "endereco": "jira.empresa.com/board", "tela": "Sprint 14", "caminho": "Projetos > Faturamento", "secoes": ["Em andamento"], "campos": [{"rotulo": "Valor", "valor": "R$ 45.000"}], "cartao": {"numero": "#412", "titulo": "Migrar API VGV", "descricao": "Trocar endpoint legado", "responsaveis": ["Natália"], "prazo": "15/12/2026", "status": "Em andamento"}, "lista": ["Item A"], "botoes_e_abas": ["Detalhes"], "resumo": "Cartão #412 de migração da API VGV"}`, nil
				}
				return `{"programa": "Excel", "tela": "Orçamento Q4", "campos": [{"rotulo": "Total", "valor": "R$ 120.000"}], "resumo": "Planilha de orçamento Q4"}`, nil
			case strings.HasPrefix(prompt, AtaPrompt("MARCAR")[:30]):
				return `{"achou": true, "itens": [{"caixa": [100, 120, 500, 400], "rotulo": "Sexta"}]}`, nil
			}
			return "{}", nil
		},
	}
	rec := meeting()
	rec.Blocks = append(rec.Blocks, transcribe.Block{Speaker: "mic", Start: 19, End: 20, Text: "Vamos ver o VGV e o Jira."})
	_, err := BuildAta(context.Background(), AtaRequest{
		Recording: rec, Parts: []string{"resumo"},
		StartedAt: time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC),
		Screen:    &AtaScreen{Frames: frames, Index: index, Strict: true},
	}, ai)
	if err != nil {
		t.Fatal(err)
	}
	if sentidoCalled {
		t.Fatal("SENTIDO_TELA (which tells the model not to transcribe) must not be called for screens without OCR")
	}
	if lerTelaCalls != 2 {
		t.Fatalf("expected LER_TELA to read both distinct screens without OCR, got %d calls", lerTelaCalls)
	}
	var written string
	for key, user := range ai.asked {
		if strings.HasPrefix(key, "write|") {
			written = user
		}
	}
	for _, want := range []string{
		`CARTÃO #412 "Migrar API VGV"`,
		`Valor=R$ 45.000`,
		`Total=R$ 120.000`,
		`TERMOS EXATOS DA TELA`,
		`VGV`,
	} {
		if !strings.Contains(written, want) {
			t.Fatalf("missing %q in\n%s", want, written)
		}
	}
}

func TestFindWorkAreaCropsFullFrameIndexForReadsAndPrints(t *testing.T) {
	index := ScreenIndex{
		Width: 1920, Height: 1080,
		Area:    transcribe.Box{X: 0, Y: 0, W: 1920, H: 1080},
		Screens: []transcribe.MarkedScreen{{At: 0, End: 20, Texts: []transcribe.OcrText{{Text: "Projeto Atlas", Confidence: 0.96}}}},
	}
	var croppedBox transcribe.Box
	var mu sync.Mutex
	base := &keptFrames{t: t, index: index, photos: []string{photoOf(t, color.RGBA{230, 230, 230, 255}, 1280, 720)}}
	spy := &spyCropFrames{keptFrames: base, onCrop: func(box transcribe.Box) {
		mu.Lock()
		croppedBox = box
		mu.Unlock()
	}}
	ai := &seeingAta{
		fakeAta: fakeAta{asked: map[string]string{}, answer: ataAnswers},
		see: func(prompt string) (string, error) {
			if strings.HasPrefix(prompt, AtaPrompt("AREA")[:30]) {
				return `{"caixa": [100, 100, 800, 900], "o_que_e": "planilha compartilhada"}`, nil
			}
			return screenAnswers(prompt)
		},
	}
	_, err := BuildAta(context.Background(), AtaRequest{
		Recording: meeting(), Parts: []string{"resumo"},
		StartedAt: time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC),
		Screen:    &AtaScreen{Frames: spy, Index: index, Strict: true},
	}, ai)
	if err != nil {
		t.Fatal(err)
	}
	// box [100-4, 100-6, 800+4, 900+6] = [96, 94, 804, 906] over 1920x1080 -> W < 1920, H < 1080
	if croppedBox.W <= 0 || croppedBox.W >= 1920 || croppedBox.H >= 1080 {
		t.Fatalf("expected cropped work area from AREA prompt, got %+v", croppedBox)
	}
}

type spyCropFrames struct {
	*keptFrames
	onCrop func(box transcribe.Box)
}

func (s *spyCropFrames) Crop(ctx context.Context, at float64, box transcribe.Box) (string, error) {
	s.onCrop(box)
	return s.keptFrames.Crop(ctx, at, box)
}

func TestMeetingMaterialTelaEntreAndJanelasFallBackToRecordingFrames(t *testing.T) {
	rec := meeting()
	rec.Frames = []transcribe.Frame{
		{At: 10, Text: "Planilha do orçamento · prazo sexta"},
		{At: 200, Text: "Slide final"},
	}
	m := MeetingMaterial(rec, time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC), nil, "")
	if got := m.TelaEntre(0, 60); !strings.Contains(got, "Planilha do orçamento") || strings.Contains(got, "Slide final") {
		t.Fatalf("TelaEntre fallback got %q", got)
	}
	if got := m.TelaJanelas([]float64{15}); !strings.Contains(got, "Planilha do orçamento") || strings.Contains(got, "Slide final") {
		t.Fatalf("TelaJanelas fallback got %q", got)
	}
}

func TestReadAtaScreenRunsVisualStagesInParallel(t *testing.T) {
	t.Run("findWorkArea and pointAt run concurrently with speakersFromTiles", func(t *testing.T) {
		frames := meetingScreen(t) // full-frame 1920x1080 area -> triggers findWorkArea
		tilesStarted := make(chan struct{})
		areaStarted := make(chan struct{})
		pointStarted := make(chan struct{})
		releaseTiles := make(chan struct{})
		var tilesOnce, areaOnce, pointOnce sync.Once

		tilesPrompts, _ := screenPrompts()
		ai := &seeingAta{
			fakeAta: fakeAta{asked: map[string]string{}, answer: func(system, user string) string {
				if system == prompts.Text("SCREEN_ASKS_PROMPT") {
					pointOnce.Do(func() { close(pointStarted) })
					return `{"horas": ["00:10"]}`
				}
				return ataAnswers(system, user)
			}},
			see: func(prompt string) (string, error) {
				switch {
				case prompt == tilesPrompts.Who || prompt == tilesPrompts.Tiles:
					tilesOnce.Do(func() { close(tilesStarted) })
					<-releaseTiles
					return screenAnswers(prompt)
				case strings.HasPrefix(prompt, AtaPrompt("AREA")[:30]):
					areaOnce.Do(func() { close(areaStarted) })
					return `{"caixa": [100, 100, 800, 900], "o_que_e": "planilha"}`, nil
				default:
					return screenAnswers(prompt)
				}
			},
		}

		doneCh := make(chan error, 1)
		go func() {
			_, err := BuildAta(context.Background(), AtaRequest{
				Recording: meeting(),
				Parts:     []string{"resumo"},
				StartedAt: time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC),
				Screen:    &AtaScreen{Frames: frames, Index: frames.index, Strict: true},
			}, ai)
			doneCh <- err
		}()

		timeout := time.After(3 * time.Second)
		for _, ch := range []struct {
			name string
			c    chan struct{}
		}{
			{"speakersFromTiles", tilesStarted},
			{"findWorkArea", areaStarted},
			{"pointAt", pointStarted},
		} {
			select {
			case <-ch.c:
			case <-timeout:
				close(releaseTiles)
				t.Fatalf("timed out waiting for %s to start concurrently while speakersFromTiles is blocked", ch.name)
			}
		}
		close(releaseTiles)
		if err := <-doneCh; err != nil {
			t.Fatalf("BuildAta failed: %v", err)
		}
	})

	t.Run("LER_TELA starts as soon as findWorkArea and pointAt finish without waiting for speakersFromTiles", func(t *testing.T) {
		index := ScreenIndex{
			Width: 1920, Height: 1080,
			Area: transcribe.Box{X: 0, Y: 0, W: 1920, H: 1080},
			Screens: []transcribe.MarkedScreen{
				{At: 0, End: 20}, // no OCR -> LER_TELA
			},
		}
		frames := &keptFrames{t: t, index: index, photos: []string{photoOf(t, color.RGBA{230, 230, 230, 255}, 1280, 720)}}
		tilesStarted := make(chan struct{})
		lerTelaStarted := make(chan struct{})
		releaseTiles := make(chan struct{})
		var tilesOnce, lerOnce sync.Once

		tilesPrompts, _ := screenPrompts()
		ai := &seeingAta{
			fakeAta: fakeAta{asked: map[string]string{}, answer: func(system, user string) string {
				if system == prompts.Text("SCREEN_ASKS_PROMPT") {
					return `{"horas": ["00:10"]}`
				}
				return ataAnswers(system, user)
			}},
			see: func(prompt string) (string, error) {
				switch {
				case prompt == tilesPrompts.Who || prompt == tilesPrompts.Tiles:
					tilesOnce.Do(func() { close(tilesStarted) })
					<-releaseTiles
					return screenAnswers(prompt)
				case strings.HasPrefix(prompt, AtaPrompt("AREA")[:30]):
					return `{"caixa": [100, 100, 800, 900], "o_que_e": "planilha"}`, nil
				case strings.HasPrefix(prompt, AtaPrompt("LER_TELA")[:30]):
					lerOnce.Do(func() { close(lerTelaStarted) })
					return `{"programa": "Sheets", "tela": "Orçamento", "campos": [{"rotulo": "Prazo", "valor": "sexta"}], "resumo": "Planilha de orçamento"}`, nil
				default:
					return screenAnswers(prompt)
				}
			},
		}

		type res struct {
			done AtaResult
			err  error
		}
		doneCh := make(chan res, 1)
		go func() {
			d, err := BuildAta(context.Background(), AtaRequest{
				Recording: meeting(),
				Parts:     []string{"resumo"},
				StartedAt: time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC),
				Screen:    &AtaScreen{Frames: frames, Index: index, Strict: true},
			}, ai)
			doneCh <- res{d, err}
		}()

		select {
		case <-tilesStarted:
		case <-time.After(3 * time.Second):
			close(releaseTiles)
			t.Fatal("timed out waiting for speakersFromTiles to start")
		}
		// LER_TELA MUST start BEFORE speakersFromTiles is released!
		select {
		case <-lerTelaStarted:
		case <-time.After(3 * time.Second):
			close(releaseTiles)
			t.Fatal("LER_TELA did not start while speakersFromTiles was blocked — LER_TELA is still waiting on speakersFromTiles")
		}
		close(releaseTiles)
		r := <-doneCh
		if r.err != nil {
			t.Fatalf("BuildAta failed: %v", r.err)
		}
		if r.done.Recording.Speakers[0].Name != "Bruno Costa" || !r.done.Renamed {
			t.Fatalf("expected speaker names from tiles to still be applied, got %+v", r.done.Recording.Speakers)
		}
		var written string
		for key, user := range ai.asked {
			if strings.HasPrefix(key, "write|") {
				written = user
			}
		}
		if !strings.Contains(written, "Prazo=sexta") {
			t.Fatalf("expected LER_TELA output in Ata write prompt, got:\n%s", written)
		}
	})
}
