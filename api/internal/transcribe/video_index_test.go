package transcribe

import (
	"context"
	"image/jpeg"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// T211 (dono, 28/11: "mídia é mídia"; research R34): the index of the screens of a video, ported from src/lib/generation/scene-index.ts with
// the same tables as src/test/generation/scene-index.test.ts, so the server finds the screens the browser found.

const tw, th = 160, 90

func paint(f func(x, y int) byte) Gray {
	data := make([]byte, tw*th)
	for y := 0; y < th; y++ {
		for x := 0; x < tw; x++ {
			data[y*tw+x] = f(x, y)
		}
	}
	return Gray{Width: tw, Height: th, Data: data}
}

var (
	blankGray = paint(func(x, y int) byte { return 230 })
	sheetGray = paint(func(x, y int) byte {
		if y%10 < 3 && x%7 < 5 {
			return 40
		}
		return 230
	})
	formulaGray = paint(func(x, y int) byte {
		if y < 10 && x < 80 {
			if x%4 < 2 {
				return 20
			}
			return 230
		}
		return sheetGray.Data[y*tw+x]
	})
	cursorGray = paint(func(x, y int) byte {
		if x >= 50 && x < 56 && y >= 30 && y < 36 {
			return 0
		}
		return sheetGray.Data[y*tw+x]
	})
	menuGray = paint(func(x, y int) byte {
		if x < 80 {
			return 90
		}
		return 230
	})
)

func TestSceneTimesEvery2sNeverMoreThanTheCap(t *testing.T) {
	if got := SceneTimes(9); !reflect.DeepEqual(got, []float64{1, 3, 5, 7}) {
		t.Fatalf("SceneTimes(9) = %v", got)
	}
	if got := len(SceneTimes(10_000)); got > 1200 {
		t.Fatalf("%d thumbnails", got)
	}
}

func TestChangedShareCountsThe16x9BlocksThatChanged(t *testing.T) {
	if got := changedShare(sheetGray, sheetGray); got != 0 {
		t.Fatalf("same: %v", got)
	}
	if got := changedShare(sheetGray, cursorGray); math.Abs(got-1.0/144) > 1e-9 {
		t.Fatalf("cursor: %v", got)
	}
	if got := changedShare(sheetGray, formulaGray); got < 0.05 {
		t.Fatalf("formula: %v", got)
	}
	if got := changedShare(blankGray, sheetGray); got <= 0.5 {
		t.Fatalf("blank to sheet: %v", got)
	}
}

func TestAScreenCountsOnceTheCursorNeverAndAChangeOnlyWhenItStaysStill(t *testing.T) {
	frames := []Gray{blankGray, blankGray, sheetGray, cursorGray, sheetGray, menuGray, sheetGray, formulaGray, formulaGray, blankGray, blankGray}
	times := make([]float64, len(frames))
	for i := range frames {
		times[i] = float64(1 + i*2)
	}
	want := []MarkedScreen{{At: 1, End: 5}, {At: 5, End: 15}, {At: 15, End: 19}, {At: 19, End: 23}}
	if got := screensAt(distinctScreens(grays(frames)), times, 23); !reflect.DeepEqual(got, want) {
		t.Fatalf("screens %v", got)
	}
}

func TestAScreenThatComesBackCountsAgain(t *testing.T) {
	frames := []Gray{sheetGray, sheetGray, blankGray, blankGray, sheetGray, sheetGray}
	got := screensAt(distinctScreens(grays(frames)), []float64{1, 3, 5, 7, 9, 11}, 12)
	ats := []float64{}
	for _, s := range got {
		ats = append(ats, s.At)
	}
	if !reflect.DeepEqual(ats, []float64{1, 5, 9}) {
		t.Fatalf("at %v", ats)
	}
}

func TestTheSharedAreaIsWhatChangesInSteps(t *testing.T) {
	frames := []Gray{}
	for index := 0; index < 60; index++ {
		frames = append(frames, paint(func(x, y int) byte {
			if x >= 130 {
				return byte((index*37 + x*11 + y*7) % 251)
			}
			if x >= 30 && x < 110 && y >= 20 && y < 70 {
				if (index/10)%2 == 1 && x%6 < 3 {
					return 40
				}
				return 220
			}
			return 120
		}))
	}
	area := activityArea(grays(frames))
	if area == nil {
		t.Fatal("no area")
	}
	near := func(got, want float64) bool { return math.Abs(got-want) < 0.05 }
	if !near(area.X, 30.0/tw) || !near(area.Y, 20.0/th) || !near(area.X+area.W, 110.0/tw) || !near(area.Y+area.H, 70.0/th) {
		t.Fatalf("area %+v", *area)
	}
	still := []Gray{}
	for i := 0; i < 30; i++ {
		still = append(still, blankGray)
	}
	if activityArea(grays(still)) != nil || activityArea(grays(frames[:2])) != nil {
		t.Fatal("an area without content changing in steps")
	}
}

// video is `colors` one after the other, `seconds` each, VP9 in WebM as the app records, with a key frame only at the start.
func video(t *testing.T, seconds int, colors ...string) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("sem ffmpeg nesta máquina")
	}
	args := []string{"-loglevel", "error"}
	inputs := ""
	for n, color := range colors {
		args = append(args, "-f", "lavfi", "-i", "color=c="+color+":s=320x180:r=5:d="+strconv.Itoa(seconds))
		inputs += "[" + strconv.Itoa(n) + "]"
	}
	path := filepath.Join(t.TempDir(), "video.webm")
	args = append(args, "-filter_complex", inputs+"concat=n="+strconv.Itoa(len(colors))+":v=1:a=0", "-c:v", "libvpx-vp9", "-b:v", "100k", "-g", "1000", "-y", path)
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	return path
}

func TestIndexVideoFindsTheScreensInOnePassAndKeepsOnlyTheirPhotos(t *testing.T) {
	media := video(t, 12, "red", "white")
	dir := t.TempDir()
	fractions := []float64{}
	made, err := IndexVideo(context.Background(), "ffmpeg", media, dir, func(f float64) { fractions = append(fractions, f) })
	if err != nil {
		t.Fatal(err)
	}
	ats := []float64{}
	for _, s := range made.Index.Screens {
		ats = append(ats, s.At)
	}
	if !reflect.DeepEqual(ats, []float64{1, 13}) || made.Index.Screens[1].End != 24 {
		t.Fatalf("screens %+v", made.Index.Screens)
	}
	if made.Index.Width != 320 || made.Index.Height != 180 || made.Index.MadeBy != "servidor" || made.Index.Dark {
		t.Fatalf("index %+v", made.Index)
	}
	if len(made.Photos) != 2 {
		t.Fatalf("photos %v", made.Photos)
	}
	for n, path := range made.Photos {
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		picture, err := jpeg.Decode(file)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		r, g, b, _ := picture.At(10, 10).RGBA()
		white := r>>8 > 200 && g>>8 > 200 && b>>8 > 200
		if (n == 0 && (white || r>>8 < 200)) || (n == 1 && !white) {
			t.Fatalf("photo %d is not its screen: %d %d %d", n, r>>8, g>>8, b>>8)
		}
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(left) != 2 {
		t.Fatalf("left on disk: %v", left)
	}
	if len(fractions) == 0 || fractions[len(fractions)-1] != 1 {
		t.Fatalf("progress %v", fractions)
	}
}

func TestIndexVideoSaysADarkVideoIsDark(t *testing.T) {
	made, err := IndexVideo(context.Background(), "ffmpeg", video(t, 6, "black"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !made.Index.Dark {
		t.Fatalf("index %+v", made.Index)
	}
}

func TestIndexVideoFailsOnWhatIsNotAVideo(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("sem ffmpeg nesta máquina")
	}
	path := filepath.Join(t.TempDir(), "nada.webm")
	_ = os.WriteFile(path, []byte("nada"), 0o600)
	if _, err := IndexVideo(context.Background(), "ffmpeg", path, t.TempDir(), nil); err == nil {
		t.Fatal("no error")
	}
}

// TestMedidaIndiceVideo: the index of a real video (ESTUDO_MEDIDA_VIDEO), its time, its screens, the bytes of their photos and the
// memory of the ffmpeg. Skipped without it. Run it locked, as the server's task of the index (256 MB):
//
//	go test -c -o indice ./internal/transcribe
//	ESTUDO_MEDIDA_VIDEO=<reunião.webm> systemd-run --user --scope -p MemoryMax=256M -p MemorySwapMax=0 -p CPUQuota=100% \
//	  ./indice -test.run TestMedidaIndiceVideo -test.v
func TestMedidaIndiceVideo(t *testing.T) {
	media := os.Getenv("ESTUDO_MEDIDA_VIDEO")
	if media == "" {
		t.Skip("sem ESTUDO_MEDIDA_VIDEO")
	}
	started := time.Now()
	made, err := IndexVideo(context.Background(), "ffmpeg", media, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	total := int64(0)
	for _, path := range made.Photos {
		if info, err := os.Stat(path); err == nil {
			total += info.Size()
		}
	}
	var usage syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_CHILDREN, &usage)
	t.Logf("%.1f s, %d telas, fotos %.1f MB, área %+v, ffmpeg %d MB, Go %d MB", time.Since(started).Seconds(), len(made.Index.Screens), float64(total)/(1<<20), made.Index.Area, usage.Maxrss/1024, peakSelfMB())
}

func peakSelfMB() int {
	status, _ := os.ReadFile("/proc/self/status")
	for _, line := range strings.Split(string(status), "\n") {
		if strings.HasPrefix(line, "VmHWM:") {
			kb, _ := strconv.Atoi(strings.Fields(line)[1])
			return kb / 1024
		}
	}
	return 0
}
