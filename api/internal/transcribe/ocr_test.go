package transcribe

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"testing"
)

func TestVisionFrameBudget(t *testing.T) {
	cases := []struct {
		dur  float64
		want int
	}{
		{0, 4},
		{300, 4},
		{1800, 4},
		{1801, 8},
		{3600, 8},
		{5400, 12},
		{14400, 12},
	}
	for _, tc := range cases {
		if got := VisionFrameBudget(tc.dur); got != tc.want {
			t.Fatalf("VisionFrameBudget(%.0f) = %d, want %d", tc.dur, got, tc.want)
		}
	}
}

func TestParseTesseractTSV(t *testing.T) {
	tsv := strings.Join([]string{
		"level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext",
		"5\t1\t1\t1\t1\t1\t0\t0\t10\t10\t96.0\tProjeto",
		"5\t1\t1\t1\t1\t2\t12\t0\t10\t10\t94.0\tAtlas",
		"5\t1\t1\t1\t2\t1\t0\t20\t10\t10\t20.0\truido",
		"5\t1\t1\t1\t3\t1\t0\t40\t10\t10\t88.0\thttps://erp.acme.com.br/dre",
	}, "\n")
	got := parseTesseractTSV(tsv)
	if len(got) != 2 {
		t.Fatalf("expected 2 lines, got %+v", got)
	}
	if got[0].Text != "Projeto Atlas" || got[0].Confidence != 0.95 {
		t.Fatalf("unexpected first line: %+v", got[0])
	}
	if got[1].Text != "https://erp.acme.com.br/dre" || got[1].Confidence != 0.88 {
		t.Fatalf("unexpected second line: %+v", got[1])
	}
}

func TestResizeJPEGDataURL(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2560, 1440))
	for y := 0; y < 1440; y++ {
		for x := 0; x < 2560; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 40, G: 120, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	orig := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	resized := ResizeJPEGDataURL(orig, 1280, 80)
	if resized == orig {
		t.Fatal("expected 2560px image to be downscaled")
	}
	comma := strings.IndexByte(resized, ',')
	raw, err := base64.StdEncoding.DecodeString(resized[comma+1:])
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 1280 || cfg.Height != 720 {
		t.Fatalf("expected 1280x720, got %dx%d", cfg.Width, cfg.Height)
	}
	// Already <= 1280px JPEG should be returned untouched
	if again := ResizeJPEGDataURL(resized, 1280, 80); again != resized {
		t.Fatal("expected already-1280px JPEG to be returned unchanged")
	}
}

func TestBuildOCRScreenSummariesDeduplicates(t *testing.T) {
	screens := []MarkedScreen{
		{At: 0, End: 30, Texts: []OcrText{{Text: "Portal Financeiro", Confidence: 0.95}, {Text: "DRE 2026", Confidence: 0.91}}},
		{At: 30, End: 60, Texts: []OcrText{{Text: "Portal Financeiro", Confidence: 0.95}, {Text: "DRE 2026", Confidence: 0.91}}},
		{At: 60, End: 90, Texts: []OcrText{{Text: "Painel RH", Confidence: 0.92}}},
	}
	got := BuildOCRScreenSummaries(screens)
	if len(got) != 2 {
		t.Fatalf("expected 2 deduplicated summaries, got %+v", got)
	}
	if got[0].At != 0 || got[0].End != 60 || got[0].Source != "ocr" {
		t.Fatalf("unexpected first summary: %+v", got[0])
	}
	if got[1].Tela != "Painel RH" {
		t.Fatalf("unexpected second summary: %+v", got[1])
	}
}
