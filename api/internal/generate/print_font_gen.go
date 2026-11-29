//go:build ignore

// print_font_gen.go makes print_font.bin: the letters the prints of the Ata are written with (src/lib/generation/prints.ts draws them
// with the browser's sans-serif), rasterized once from Noto Sans by the ffmpeg's drawtext, so the server draws text with no font file and
// no library. Run from api/internal/generate with `go run print_font_gen.go` after changing the sizes or the letters.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

const (
	canvasW  = 420
	canvasH  = 120
	penX     = 20
	baseline = 80
	emSpace  = " "
	fonts    = "/usr/share/fonts/noto/"
)

type face struct {
	name, file, fallback string
	size                 int
	runes                []rune
}

func textRunes() []rune {
	out := []rune{}
	for r := rune(32); r <= 126; r++ {
		out = append(out, r)
	}
	for r := rune(160); r <= 255; r++ {
		out = append(out, r)
	}
	return append(out, 0x2013, 0x2014, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2026, 0x20AC, 0x25B8, 0x25B6, 0x2192, 0x2190, 0x2264, 0x2265, 0x2713)
}

// fromFallback are the letters Noto Sans does not have (the browser takes them from another font, as here).
var fromFallback = map[rune]bool{0x25B8: true, 0x25B6: true, 0x2192: true, 0x2190: true, 0x2264: true, 0x2265: true, 0x2713: true}

func digits() []rune { return []rune("0123456789") }

// render draws the text at the pen penX on the baseline and gives the coverage (0 to 255) of each pixel.
func render(work, file string, size int, text string) ([]byte, error) {
	path := filepath.Join(work, "texto.txt")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return nil, err
	}
	filter := "format=rgb24,drawtext=fontfile=" + file + ":textfile=" + path + ":fontsize=" + strconv.Itoa(size) + ":fontcolor=white:x=" + strconv.Itoa(penX) + ":y=" + strconv.Itoa(baseline) + ":y_align=baseline:expansion=none"
	command := exec.Command("ffmpeg", "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", fmt.Sprintf("color=c=black:s=%dx%d:d=1", canvasW, canvasH), "-frames:v", "1", "-vf", filter, "-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1")
	var said bytes.Buffer
	command.Stderr = &said
	out, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, said.String())
	}
	if len(out) != canvasW*canvasH*3 {
		return nil, fmt.Errorf("%q: %d bytes", text, len(out))
	}
	gray := make([]byte, canvasW*canvasH)
	for i := range gray {
		gray[i] = out[i*3]
	}
	return gray, nil
}

// inkColumns is the first and last column with ink between two columns (inclusive); -1 when none.
func inkColumns(gray []byte, from, to int) (int, int) {
	first, last := -1, -1
	for x := max(0, from); x <= min(canvasW-1, to); x++ {
		for y := 0; y < canvasH; y++ {
			if gray[y*canvasW+x] > 0 {
				if first < 0 {
					first = x
				}
				last = x
				break
			}
		}
	}
	return first, last
}

type metrics struct{ widthH, advH, advEm int }

func measure(work, file string, size int) (metrics, error) {
	one, err := render(work, file, size, "H")
	if err != nil {
		return metrics{}, err
	}
	left, right := inkColumns(one, 0, canvasW-1)
	widthH := right - left + 1
	two, err := render(work, file, size, "HH")
	if err != nil {
		return metrics{}, err
	}
	_, end := inkColumns(two, 0, canvasW-1)
	advH := end - widthH + 1 - left
	spaced, err := render(work, file, size, "H"+emSpace+"H")
	if err != nil {
		return metrics{}, err
	}
	_, end = inkColumns(spaced, 0, canvasW-1)
	return metrics{widthH: widthH, advH: advH, advEm: end - widthH + 1 - left - advH}, nil
}

func main() {
	work, err := os.MkdirTemp("", "fonte-print-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(work)
	faces := []face{
		{"legenda", fonts + "NotoSans-Regular.ttf", fonts + "NotoSansMono-Regular.ttf", 19, textRunes()},
		{"rotulo", fonts + "NotoSans-SemiBold.ttf", fonts + "NotoSansMono-SemiBold.ttf", 17, textRunes()},
		{"selo", fonts + "NotoSans-Bold.ttf", fonts + "NotoSansMono-Bold.ttf", 17, digits()},
		{"selo-canto", fonts + "NotoSans-Bold.ttf", fonts + "NotoSansMono-Bold.ttf", 14, digits()},
	}
	var out bytes.Buffer
	out.WriteString("PF1")
	out.WriteByte(byte(len(faces)))
	put := func(value any) { _ = binary.Write(&out, binary.LittleEndian, value) }
	for _, f := range faces {
		measured := map[string]metrics{}
		for _, file := range []string{f.file, f.fallback} {
			if measured[file], err = measure(work, file, f.size); err != nil {
				panic(err)
			}
		}
		out.WriteByte(byte(len(f.name)))
		out.WriteString(f.name)
		out.WriteByte(byte(f.size))
		put(uint16(len(f.runes)))
		for _, r := range f.runes {
			file := f.file
			if fromFallback[r] {
				file = f.fallback
			}
			m := measured[file]
			gray, err := render(work, file, f.size, "H"+emSpace+string(r)+emSpace+"H")
			if err != nil {
				panic(err)
			}
			left, end := inkColumns(gray, 0, canvasW-1)
			lastH := end - m.widthH + 1
			advance := lastH - left - m.advH - 2*m.advEm
			pen := penX + m.advH + m.advEm
			first, last := inkColumns(gray, left+m.widthH, lastH-1)
			top, bottom := -1, -1
			if first >= 0 {
				for y := 0; y < canvasH; y++ {
					for x := first; x <= last; x++ {
						if gray[y*canvasW+x] > 0 {
							if top < 0 {
								top = y
							}
							bottom = y
							break
						}
					}
				}
			}
			put(uint32(r))
			put(int16(advance))
			if first < 0 {
				put([3]int16{0, 0, 0})
				put(int16(0))
				continue
			}
			w, h := last-first+1, bottom-top+1
			put([3]int16{int16(first - pen), int16(top - baseline), int16(w)})
			put(int16(h))
			for y := top; y <= bottom; y++ {
				out.Write(gray[y*canvasW+first : y*canvasW+last+1])
			}
		}
		fmt.Printf("%s %d: %d letras, H %d, espaço largo %d\n", f.name, f.size, len(f.runes), measured[f.file].advH, measured[f.file].advEm)
	}
	var packed bytes.Buffer
	zipped, _ := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	_, _ = zipped.Write(out.Bytes())
	_ = zipped.Close()
	if err := os.WriteFile("print_font.bin", packed.Bytes(), 0o644); err != nil {
		panic(err)
	}
	fmt.Println("print_font.bin:", packed.Len(), "bytes")
}
