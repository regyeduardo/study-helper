package transcribe

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// T211 (dono, 28/11: "mídia é mídia"; research R34): the screens of a video in the App, found once, in the background, as soon as the
// video is kept, so that reading the screen later opens no video at all (the moments the speech points to are looked up in the index,
// as with the screens the recording marks). One pass of ffmpeg decodes the video once: a gray thumbnail of 256×144 and a JPEG of 1280 px
// of each moment of SceneTimes; the index is the one of src/lib/generation/scene-index.ts (the shared area by the activity mask, the
// distinct screens inside it), with the same numbers, and only the photos of the screens kept stay on disk.

// Gray is a grayscale picture, one byte (0 to 255) per pixel.
type Gray struct {
	Width, Height int
	Data          []byte
}

// Area is a rectangle in fractions (0 to 1) of the frame.
type Area struct{ X, Y, W, H float64 }

// Box is a rectangle in pixels of the video.
type Box struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// VideoIndex is what the index keeps of a video: its size, the shared area, the screens and whether it is all dark.
type VideoIndex struct {
	Width   int            `json:"width"`
	Height  int            `json:"height"`
	Area    Box            `json:"area"`
	MadeBy  string         `json:"madeBy"`
	Screens []MarkedScreen `json:"screens"`
	Dark    bool           `json:"dark,omitempty"`
}

// IndexedVideo is the index and the JPEG of each of its screens, in order.
type IndexedVideo struct {
	Index  VideoIndex
	Photos []string
}

const (
	thumbWidth      = 256
	thumbHeight     = 144
	indexPhotoWidth = 1280
	sceneStep       = 2.0
	maxThumbs       = 1200
	// a block changed when its mean gray difference passes this (0 to 255)
	blockChange = 8
	// the share of the 16×9 blocks that must change for a new screen, and below which the next thumbnail shows the same screen
	newScreen  = 0.05
	stillShare = 0.02
	// the activity mask on 32×18 blocks: the frame of the call never changes, the tiles of the cameras change almost all the time
	maskChange  = 4
	maskMin     = 0.015
	maskMax     = 0.2
	maskMinSize = 0.08
	// a thumbnail this dark and this flat shows nothing (the gray of transcribe_job.go's darkVideo)
	darkGray = 24
	flatGray = 4
	// the decoder of the pass uses the server's 2 vCPU (dono, 28/11: "pode deixar 256 e 2 threads", for every task): 174 s on 1 core of
	// the measuring machine for the 1h30 of 27/11, the ffmpeg at 193 MB, within the 256 MB of a task (FR-081)
	indexThreads = 2
)

// averageGrayMix makes red, green and blue their mean, as the browser's thumbnails (the same filter as media_thumbs.go's averageGray).
const averageGrayMix = "colorchannelmixer=rr=0.3333:rg=0.3334:rb=0.3333:gr=0.3333:gg=0.3334:gb=0.3333:br=0.3333:bg=0.3334:bb=0.3333"

// SceneTimes is one moment every 2 s, from 1 s (further apart in very long videos: never more than 1200).
func SceneTimes(duration float64) []float64 {
	step := math.Max(sceneStep, duration/maxThumbs)
	out := []float64{}
	for t := 1.0; t < duration; t += step {
		out = append(out, math.Round(t*10)/10)
	}
	return out
}

// frames are the thumbnails in order, in memory or in a file.
type frames interface {
	Len() int
	At(i int) Gray
}

type grays []Gray

func (g grays) Len() int      { return len(g) }
func (g grays) At(i int) Gray { return g[i] }

// grayFile are thumbnails back to back in a file (1200 of 256×144 are 44 MB: they never go into memory together).
type grayFile struct {
	file          *os.File
	width, height int
	count         int
	err           error
}

func (g *grayFile) Len() int { return g.count }

func (g *grayFile) At(i int) Gray {
	data := make([]byte, g.width*g.height)
	if _, err := g.file.ReadAt(data, int64(i)*int64(len(data))); err != nil && g.err == nil {
		g.err = err
	}
	return Gray{Width: g.width, Height: g.height, Data: data}
}

// inArea is each thumbnail cut to the area.
type inArea struct {
	frames
	area Area
}

func (a inArea) At(i int) Gray { return region(a.frames.At(i), a.area) }

func changedBlocks(a, b Gray, columns, rows int, threshold float64) []byte {
	changed := make([]byte, columns*rows)
	for by := 0; by < rows; by++ {
		y0 := by * a.Height / rows
		y1 := max(y0+1, (by+1)*a.Height/rows)
		for bx := 0; bx < columns; bx++ {
			x0 := bx * a.Width / columns
			x1 := max(x0+1, (bx+1)*a.Width/columns)
			total := 0
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					d := int(a.Data[y*a.Width+x]) - int(b.Data[y*b.Width+x])
					if d < 0 {
						d = -d
					}
					total += d
				}
			}
			if float64(total)/float64((y1-y0)*(x1-x0)) > threshold {
				changed[by*columns+bx] = 1
			}
		}
	}
	return changed
}

// changedShare is the share of the 16×9 blocks that changed between two pictures of the same size.
func changedShare(a, b Gray) float64 {
	changed := changedBlocks(a, b, 16, 9, blockChange)
	sum := 0
	for _, value := range changed {
		sum += int(value)
	}
	return float64(sum) / float64(len(changed))
}

// distinctScreens is the index of each screen that changed enough from the last one kept and then stayed still; a screen that comes
// back counts again.
func distinctScreens(list frames) []int {
	n := list.Len()
	if n == 0 {
		return nil
	}
	kept := []int{0}
	last := list.At(0)
	for index := 1; index < n; index++ {
		current := list.At(index)
		still := index+1 >= n || changedShare(current, list.At(index+1)) < stillShare
		if changedShare(current, last) >= newScreen && still {
			kept = append(kept, index)
			last = current
		}
	}
	return kept
}

// screensAt: each screen kept, from its moment until the next one (the last until the end).
func screensAt(kept []int, times []float64, duration float64) []MarkedScreen {
	out := make([]MarkedScreen, 0, len(kept))
	for k, index := range kept {
		end := math.Max(duration, times[index])
		if k+1 < len(kept) {
			end = times[kept[k+1]]
		}
		out = append(out, MarkedScreen{At: times[index], End: end})
	}
	return out
}

// activityArea is the shared area: the largest patch of blocks that change now and then, never all the time; nil when there is none.
func activityArea(list frames) *Area {
	n := list.Len()
	if n < 4 {
		return nil
	}
	const columns, rows = 32, 18
	active := make([]float64, columns*rows)
	previous := list.At(0)
	for index := 1; index < n; index++ {
		current := list.At(index)
		for k, value := range changedBlocks(previous, current, columns, rows, maskChange) {
			active[k] += float64(value)
		}
		previous = current
	}
	on := make([]bool, len(active))
	for k, value := range active {
		share := value / float64(n-1)
		on[k] = share >= maskMin && share < maskMax
	}
	seen := make([]bool, len(on))
	best := []int{}
	for start := range on {
		if !on[start] || seen[start] {
			continue
		}
		patch := []int{}
		stack := []int{start}
		seen[start] = true
		for len(stack) > 0 {
			k := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			patch = append(patch, k)
			x, y := k%columns, k/columns
			for _, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				nx, ny := x+d[0], y+d[1]
				next := ny*columns + nx
				if nx < 0 || ny < 0 || nx >= columns || ny >= rows || !on[next] || seen[next] {
					continue
				}
				seen[next] = true
				stack = append(stack, next)
			}
		}
		if len(patch) > len(best) {
			best = patch
		}
	}
	if len(best) == 0 {
		return nil
	}
	minX, minY, maxX, maxY := columns, rows, -1, -1
	for _, k := range best {
		minX, maxX = min(minX, k%columns), max(maxX, k%columns)
		minY, maxY = min(minY, k/columns), max(maxY, k/columns)
	}
	area := Area{X: float64(minX) / columns, Y: float64(minY) / rows, W: float64(maxX-minX+1) / columns, H: float64(maxY-minY+1) / rows}
	if area.W*area.H < maskMinSize {
		return nil
	}
	return &area
}

func clampInt(value, low, high int) int { return min(high, max(low, value)) }

// region is the part of a picture inside the area.
func region(frame Gray, area Area) Gray {
	x0 := clampInt(int(math.Round(area.X*float64(frame.Width))), 0, frame.Width-1)
	y0 := clampInt(int(math.Round(area.Y*float64(frame.Height))), 0, frame.Height-1)
	x1 := clampInt(int(math.Round((area.X+area.W)*float64(frame.Width))), x0+1, frame.Width)
	y1 := clampInt(int(math.Round((area.Y+area.H)*float64(frame.Height))), y0+1, frame.Height)
	width := x1 - x0
	data := make([]byte, width*(y1-y0))
	for y := y0; y < y1; y++ {
		copy(data[(y-y0)*width:], frame.Data[y*frame.Width+x0:y*frame.Width+x1])
	}
	return Gray{Width: width, Height: y1 - y0, Data: data}
}

// toBox: fractions of the frame to a box in pixels of the video (even numbers, as the rest of the pipeline).
func toBox(area Area, width, height int) Box {
	even := func(value float64) int { return int(math.Round(value/2)) * 2 }
	return Box{X: even(area.X * float64(width)), Y: even(area.Y * float64(height)), W: even(area.W * float64(width)), H: even(area.H * float64(height))}
}

// grayStats is the mean and the spread (standard deviation) of a thumbnail.
func grayStats(data []byte) (float64, float64) {
	sum := 0.0
	for _, value := range data {
		sum += float64(value)
	}
	mean := sum / float64(max(1, len(data)))
	variance := 0.0
	for _, value := range data {
		variance += (float64(value) - mean) * (float64(value) - mean)
	}
	return mean, math.Sqrt(variance / float64(max(1, len(data))))
}

// probeVideo is the size of the video and the length of the media, by ffprobe.
func probeVideo(ctx context.Context, ffmpeg, media string) (int, int, float64, error) {
	ffprobe := "ffprobe"
	if dir := filepath.Dir(ffmpeg); dir != "." {
		ffprobe = filepath.Join(dir, "ffprobe")
	}
	out, err := exec.CommandContext(ctx, ffprobe, "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height:format=duration", "-of", "default=noprint_wrappers=1", media).Output()
	if err != nil {
		return 0, 0, 0, fmt.Errorf("o vídeo não abriu: %v", err)
	}
	width, height, duration := 0, 0, 0.0
	for _, line := range strings.Split(string(out), "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "width":
			width, _ = strconv.Atoi(value)
		case "height":
			height, _ = strconv.Atoi(value)
		case "duration":
			duration, _ = strconv.ParseFloat(value, 64)
		}
	}
	if width == 0 || height == 0 {
		return 0, 0, 0, fmt.Errorf("a mídia não tem imagem")
	}
	if duration <= 0 {
		// a WebM of the MediaRecorder says no length: the time of its last packet (read without decoding, 0.3 s for 1h30)
		packets, err := exec.CommandContext(ctx, ffprobe, "-v", "error", "-select_streams", "v:0", "-show_entries", "packet=pts_time", "-of", "csv=p=0", media).Output()
		if err != nil {
			return 0, 0, 0, fmt.Errorf("o vídeo não abriu: %v", err)
		}
		for _, line := range strings.Split(string(packets), "\n") {
			if at, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line), ",")), 64); err == nil {
				duration = math.Max(duration, at)
			}
		}
	}
	return width, height, duration, nil
}

// IndexVideo finds the screens of the video in one pass of ffmpeg, into `dir`: only the JPEG of each screen kept stays there. `progress`
// says how much of the video was read (0 to 1).
func IndexVideo(ctx context.Context, ffmpeg, media, dir string, progress func(fraction float64)) (IndexedVideo, error) {
	say := func(fraction float64) {
		if progress != nil {
			progress(fraction)
		}
	}
	width, height, duration, err := probeVideo(ctx, ffmpeg, media)
	if err != nil {
		return IndexedVideo{}, err
	}
	times, start := SceneTimes(duration), 1.0
	if len(times) == 0 {
		times, start = []float64{0}, 0
	}
	number := func(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }
	level := "max(0,floor(log(max(iw/" + strconv.Itoa(thumbWidth) + ",ih/" + strconv.Itoa(thumbHeight) + "))/log(2)+0.000001))"
	graph := "[0:v]fps=fps=1/" + number(math.Max(sceneStep, duration/maxThumbs)) + ":start_time=" + number(start) + ":round=up,split=2[t][p];" +
		"[t]format=rgb24,scale=w='trunc(iw/pow(2," + level + "))':h='trunc(ih/pow(2," + level + "))':flags=area," +
		"scale=" + strconv.Itoa(thumbWidth) + ":" + strconv.Itoa(thumbHeight) + ":flags=fast_bilinear," + averageGrayMix + ",format=gray[g];" +
		"[p]scale='min(" + strconv.Itoa(indexPhotoWidth) + ",iw)':-2[j]"
	count := strconv.Itoa(len(times))
	command := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-loglevel", "error", "-threads", strconv.Itoa(indexThreads), "-copyts", "-i", media, "-an", "-sn", "-dn",
		"-filter_complex", graph, "-filter_complex_threads", "1",
		"-map", "[g]", "-frames:v", count, "-f", "rawvideo", "pipe:1",
		"-map", "[j]", "-frames:v", count, "-fps_mode", "passthrough", "-q:v", "3", "-start_number", "0", "-f", "image2", filepath.Join(dir, "q-%d.jpg"))
	stdout, err := command.StdoutPipe()
	if err != nil {
		return IndexedVideo{}, err
	}
	var errOut bytes.Buffer
	command.Stderr = &errOut
	thumbsPath := filepath.Join(dir, "cinzas.raw")
	thumbs, err := os.Create(thumbsPath)
	if err != nil {
		return IndexedVideo{}, err
	}
	defer func() {
		thumbs.Close()
		os.Remove(thumbsPath)
	}()
	if err := command.Start(); err != nil {
		return IndexedVideo{}, fmt.Errorf("o ffmpeg não abriu: %w", err)
	}
	frame := make([]byte, thumbWidth*thumbHeight)
	read, dark := 0, true
	for read < len(times) {
		if _, err := io.ReadFull(stdout, frame); err != nil {
			break
		}
		if _, err := thumbs.Write(frame); err != nil {
			_ = command.Process.Kill()
			_ = command.Wait()
			return IndexedVideo{}, err
		}
		if mean, spread := grayStats(frame); mean >= darkGray || spread >= flatGray {
			dark = false
		}
		read++
		say(math.Min(0.75, float64(read)/float64(len(times))*0.75))
	}
	_, _ = io.Copy(io.Discard, stdout)
	waited := command.Wait()
	if ctx.Err() != nil {
		return IndexedVideo{}, ctx.Err()
	}
	if read == 0 {
		reason := strings.TrimSpace(firstLine(errOut.String()))
		if reason == "" && waited != nil {
			reason = waited.Error()
		}
		return IndexedVideo{}, fmt.Errorf("o vídeo não deixa ler os quadros (%s)", reason)
	}
	list := &grayFile{file: thumbs, width: thumbWidth, height: thumbHeight, count: read}
	area := Area{X: 0, Y: 0, W: 1, H: 1}
	if found := activityArea(list); found != nil {
		area = *found
	}
	kept := distinctScreens(inArea{frames: list, area: area})
	if list.err != nil {
		return IndexedVideo{}, list.err
	}
	// a screen whose JPEG did not come is left out (the one before it lasts until the next)
	withPhoto, photos, keep := []int{}, []string{}, map[string]bool{}
	for _, index := range kept {
		path := filepath.Join(dir, "q-"+strconv.Itoa(index)+".jpg")
		if _, err := os.Stat(path); err == nil {
			withPhoto, photos, keep[path] = append(withPhoto, index), append(photos, path), true
		}
	}
	if len(withPhoto) == 0 {
		return IndexedVideo{}, fmt.Errorf("o vídeo não deixa ler os quadros (nenhuma foto saiu)")
	}
	left, _ := filepath.Glob(filepath.Join(dir, "q-*.jpg"))
	for _, path := range left {
		if !keep[path] {
			os.Remove(path)
		}
	}
	screens := OCRIndexScreensProgress(ctx, screensAt(withPhoto, times[:read], duration), photos, func(done, total int) {
		if total > 0 {
			say(0.75 + 0.24*float64(done)/float64(total))
		}
	})
	if ctx.Err() != nil {
		return IndexedVideo{}, ctx.Err()
	}
	say(1)
	return IndexedVideo{
		Index:  VideoIndex{Width: width, Height: height, Area: toBox(area, width, height), MadeBy: "servidor", Screens: screens, Dark: dark},
		Photos: photos,
	}, nil
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}
