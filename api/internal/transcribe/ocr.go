package transcribe

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const (
	visionMaxWidth          = 1280
	visionJPEGQuality       = 80
	visionBatchSize         = 4
	visionFramesPer30Min    = 4
	visionFramesMaxCap      = 12
	maxLocalOCRScreens      = 24
	localOCRMinConfidence   = 0.45
	localOCRLang            = "por+eng"
	fastOCRSampleMinStepSec = 25.0
)

// tesseractBin is the local OCR binary (overridden in tests).
var tesseractBin = "tesseract"

// localOCRFn runs local OCR on a JPEG/PNG file on disk (overridden in tests).
var localOCRFn = runTesseractOCR

// VisionFrameBudget returns the proportional vision frame cap for a video duration:
// 4 frames per 30 minutes, minimum 4, hard cap 12.
func VisionFrameBudget(durationSec float64) int {
	if durationSec <= 0 {
		return visionFramesPer30Min
	}
	halfHours := int(math.Ceil(durationSec / 1800.0))
	budget := halfHours * visionFramesPer30Min
	if budget < visionFramesPer30Min {
		return visionFramesPer30Min
	}
	if budget > visionFramesMaxCap {
		return visionFramesMaxCap
	}
	return budget
}

// RunLocalOCR extracts readable text lines and confidences from an image on disk using tesseract-ocr.
// When tesseract is not installed, it returns nil, nil cleanly.
func RunLocalOCR(ctx context.Context, imagePath string) ([]OcrText, error) {
	return localOCRFn(ctx, imagePath)
}

func runTesseractOCR(ctx context.Context, imagePath string) ([]OcrText, error) {
	bin, err := exec.LookPath(tesseractBin)
	if err != nil {
		return nil, nil
	}
	out, err := exec.CommandContext(ctx, bin, imagePath, "stdout", "-l", localOCRLang, "--psm", "6", "tsv").Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Fallback to default language if por+eng traineddata is not installed locally.
		out, err = exec.CommandContext(ctx, bin, imagePath, "stdout", "--psm", "6", "tsv").Output()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, nil
		}
	}
	return parseTesseractTSV(string(out)), nil
}

// parseTesseractTSV groups Tesseract TSV word rows into lines with mean confidence in [0, 1].
func parseTesseractTSV(tsv string) []OcrText {
	type lineKey struct {
		page, block, par, line string
	}
	type lineAcc struct {
		words   []string
		confSum float64
		count   int
	}
	order := []lineKey{}
	lines := map[lineKey]*lineAcc{}
	for idx, rawLine := range strings.Split(tsv, "\n") {
		if idx == 0 {
			continue // header
		}
		cols := strings.Split(rawLine, "\t")
		if len(cols) < 12 {
			continue
		}
		text := strings.TrimSpace(cols[11])
		if text == "" {
			continue
		}
		conf, err := strconv.ParseFloat(strings.TrimSpace(cols[10]), 64)
		if err != nil || conf < 0 {
			continue
		}
		normConf := conf / 100.0
		if normConf < localOCRMinConfidence {
			continue
		}
		key := lineKey{page: cols[1], block: cols[2], par: cols[3], line: cols[4]}
		acc, ok := lines[key]
		if !ok {
			acc = &lineAcc{}
			lines[key] = acc
			order = append(order, key)
		}
		acc.words = append(acc.words, text)
		acc.confSum += normConf
		acc.count++
	}
	out := make([]OcrText, 0, len(order))
	seen := map[string]bool{}
	for _, key := range order {
		acc := lines[key]
		joined := strings.TrimSpace(strings.Join(acc.words, " "))
		if len([]rune(joined)) < 2 || seen[joined] {
			continue
		}
		seen[joined] = true
		mean := acc.confSum / float64(max(1, acc.count))
		out = append(out, OcrText{Text: joined, Confidence: math.Round(mean*100) / 100})
	}
	return out
}

// OCRIndexScreens runs local OCR in parallel (up to 2 workers) across evenly spread distinct screens
// that do not already carry OCR texts.
func OCRIndexScreens(ctx context.Context, screens []MarkedScreen, photoPaths []string) []MarkedScreen {
	return OCRIndexScreensProgress(ctx, screens, photoPaths, nil)
}

// OCRIndexScreensProgress runs local OCR across distinct screens and reports real progress after each
// screen completes (Spec 012 FR-006).
func OCRIndexScreensProgress(ctx context.Context, screens []MarkedScreen, photoPaths []string, onDone func(done, total int)) []MarkedScreen {
	if len(screens) == 0 || len(photoPaths) == 0 {
		return screens
	}
	out := append([]MarkedScreen(nil), screens...)
	candidates := []int{}
	for i := range out {
		if i < len(photoPaths) && photoPaths[i] != "" && len(out[i].Texts) == 0 {
			candidates = append(candidates, i)
		}
	}
	if len(candidates) == 0 {
		return out
	}
	if len(candidates) > maxLocalOCRScreens {
		spread := make([]int, maxLocalOCRScreens)
		for k := range spread {
			spread[k] = candidates[k*len(candidates)/maxLocalOCRScreens]
		}
		candidates = spread
	}
	workers := min(2, max(1, runtime.NumCPU()))
	sem := make(chan struct{}, workers)
	total := len(candidates)
	completed := 0
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, idx := range candidates {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if ctx.Err() != nil {
				return
			}
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			if ctx.Err() != nil {
				return
			}
			texts, err := RunLocalOCR(ctx, photoPaths[i])
			mu.Lock()
			if err == nil && len(texts) > 0 {
				out[i].Texts = texts
			}
			completed++
			if onDone != nil {
				onDone(completed, total)
			}
			mu.Unlock()
		}(idx)
	}
	wg.Wait()
	return out
}

// FastLocalOCR samples keyframes (I-frames only via -skip_frame nokey) from a video and runs
// free local OCR in parallel so standard "Só a transcrição" gets exact screen terms and summaries
// within Whisper's wall-clock window without full-video decoding.
func FastLocalOCR(ctx context.Context, ffmpeg, media, dir string) ([]MarkedScreen, []string, error) {
	if _, err := exec.LookPath(tesseractBin); err != nil && localOCRFn == nil {
		return nil, nil, nil
	}
	_, _, duration, err := probeVideo(ctx, ffmpeg, media)
	if err != nil || duration <= 0 {
		return nil, nil, err
	}
	step := math.Max(fastOCRSampleMinStepSec, duration/float64(maxLocalOCRScreens))
	times := []float64{}
	for t := 2.0; t < duration && len(times) < maxLocalOCRScreens; t += step {
		times = append(times, math.Round(t*10)/10)
	}
	if len(times) == 0 {
		times = []float64{math.Min(1.0, duration/2)}
	}
	ocrDir := filepath.Join(dir, "ocr-frames")
	if err := os.MkdirAll(ocrDir, 0o700); err != nil {
		return nil, nil, err
	}
	screens := make([]MarkedScreen, len(times))
	paths := make([]string, len(times))
	workers := min(2, max(1, runtime.NumCPU()))
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i, at := range times {
		end := duration
		if i+1 < len(times) {
			end = times[i+1]
		}
		screens[i] = MarkedScreen{At: at, End: end}
		wg.Add(1)
		go func(idx int, ts float64) {
			defer wg.Done()
			if ctx.Err() != nil {
				return
			}
			sem <- struct{}{}
			defer func() { <-sem }()
			if ctx.Err() != nil {
				return
			}
			outPath := filepath.Join(ocrDir, fmt.Sprintf("f-%02d.jpg", idx))
			cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-loglevel", "error", "-threads", "1",
				"-ss", strconv.FormatFloat(ts, 'f', 1, 64),
				"-i", media, "-an", "-sn", "-dn", "-frames:v", "1",
				"-vf", fmt.Sprintf("scale='min(%d,iw)':-2", visionMaxWidth),
				"-q:v", "4", "-y", outPath)
			if err := cmd.Run(); err != nil {
				return
			}
			if _, err := os.Stat(outPath); err == nil {
				paths[idx] = outPath
			}
		}(i, at)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	screens = OCRIndexScreens(ctx, screens, paths)
	kept := make([]MarkedScreen, 0, len(screens))
	allTexts := make([][]OcrText, 0, len(screens))
	for _, s := range screens {
		if len(s.Texts) > 0 {
			kept = append(kept, s)
			allTexts = append(allTexts, s.Texts)
		}
	}
	if len(kept) == 0 {
		return nil, nil, nil
	}
	terms := voteTerms(allTexts).Exact
	return kept, terms, nil
}

// BuildOCRScreenSummaries converts OCR-annotated screens into compact deduplicated ScreenSummaryItem entries
// suitable for persisting on a media note and reusing across Ata, Aula, Explicação, and Chat.
func BuildOCRScreenSummaries(screens []MarkedScreen) []ScreenSummaryItem {
	out := []ScreenSummaryItem{}
	prevSig := ""
	for _, s := range screens {
		lines := []string{}
		for _, item := range s.Texts {
			if item.Confidence >= localOCRMinConfidence {
				line := strings.TrimSpace(strings.Join(strings.Fields(item.Text), " "))
				if line != "" {
					lines = append(lines, line)
				}
			}
		}
		if len(lines) == 0 {
			continue
		}
		joined := strings.Join(lines, " · ")
		if runes := []rune(joined); len(runes) > 360 {
			joined = string(runes[:360]) + "…"
		}
		if joined == prevSig && len(out) > 0 {
			out[len(out)-1].End = math.Max(out[len(out)-1].End, s.End)
			continue
		}
		prevSig = joined
		title := lines[0]
		if runes := []rune(title); len(runes) > 60 {
			title = string(runes[:60])
		}
		out = append(out, ScreenSummaryItem{
			At:     s.At,
			End:    s.End,
			Tela:   title,
			Text:   "texto: " + joined,
			Source: "ocr",
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}

// ResizeJPEGDataURL downscales any JPEG/PNG data URL wider than maxWidth to maxWidth (preserving aspect ratio)
// and re-encodes as JPEG at the requested quality. If decoding fails or the image is already small JPEG, returns input unchanged.
func ResizeJPEGDataURL(dataURL string, maxWidth int, quality int) string {
	if maxWidth <= 0 || !strings.HasPrefix(dataURL, "data:image/") {
		return dataURL
	}
	comma := strings.IndexByte(dataURL, ',')
	if comma < 0 {
		return dataURL
	}
	header := dataURL[:comma]
	isJPEG := strings.Contains(header, "image/jpeg") || strings.Contains(header, "image/jpg")
	raw, err := base64.StdEncoding.DecodeString(dataURL[comma+1:])
	if err != nil || len(raw) == 0 {
		return dataURL
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return dataURL
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return dataURL
	}
	if w <= maxWidth && isJPEG {
		return dataURL
	}
	dstW, dstH := w, h
	if w > maxWidth {
		dstW = maxWidth
		dstH = max(2, int(math.Round(float64(h)*float64(maxWidth)/float64(w))))
	}
	dst := resizeBilinear(img, dstW, dstH)
	var buf bytes.Buffer
	if quality <= 0 || quality > 100 {
		quality = visionJPEGQuality
	}
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return dataURL
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func resizeBilinear(src image.Image, dstW, dstH int) *image.RGBA {
	sb := src.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	if dstW == srcW && dstH == srcH {
		for y := 0; y < dstH; y++ {
			for x := 0; x < dstW; x++ {
				dst.Set(x, y, src.At(sb.Min.X+x, sb.Min.Y+y))
			}
		}
		return dst
	}
	scaleX := float64(srcW) / float64(dstW)
	scaleY := float64(srcH) / float64(dstH)
	for y := 0; y < dstH; y++ {
		sy := (float64(y)+0.5)*scaleY - 0.5
		y0 := max(0, min(srcH-1, int(math.Floor(sy))))
		y1 := max(0, min(srcH-1, y0+1))
		fy := sy - float64(y0)
		if fy < 0 {
			fy = 0
		}
		for x := 0; x < dstW; x++ {
			sx := (float64(x)+0.5)*scaleX - 0.5
			x0 := max(0, min(srcW-1, int(math.Floor(sx))))
			x1 := max(0, min(srcW-1, x0+1))
			fx := sx - float64(x0)
			if fx < 0 {
				fx = 0
			}
			c00 := color.NRGBAModel.Convert(src.At(sb.Min.X+x0, sb.Min.Y+y0)).(color.NRGBA)
			c10 := color.NRGBAModel.Convert(src.At(sb.Min.X+x1, sb.Min.Y+y0)).(color.NRGBA)
			c01 := color.NRGBAModel.Convert(src.At(sb.Min.X+x0, sb.Min.Y+y1)).(color.NRGBA)
			c11 := color.NRGBAModel.Convert(src.At(sb.Min.X+x1, sb.Min.Y+y1)).(color.NRGBA)
			lerp := func(a, b, c, d uint8) uint8 {
				top := float64(a)*(1-fx) + float64(b)*fx
				bot := float64(c)*(1-fx) + float64(d)*fx
				return uint8(math.Round(top*(1-fy) + bot*fy))
			}
			dst.SetRGBA(x, y, color.RGBA{
				R: lerp(c00.R, c10.R, c01.R, c11.R),
				G: lerp(c00.G, c10.G, c01.G, c11.G),
				B: lerp(c00.B, c10.B, c01.B, c11.B),
				A: 255,
			})
		}
	}
	return dst
}
