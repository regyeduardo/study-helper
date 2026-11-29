package generate

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"math"
	"strings"
	"sync"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207: the prints of the Ata drawn in Go (src/lib/generation/prints.ts): a still of the screen with red boxes, numbered labels with
// arrows and a caption bar under it, as the browser draws its SVG; and the crops of the kept photos (marked-screens.ts, cropOf). Only
// image/jpeg and image/draw: the letters come from print_font.bin (print_font_gen.go), Noto Sans rasterized once.

//go:embed print_font.bin
var printFontRaw []byte

const (
	printWidth   = 1280
	printQuality = 85
	cropMax      = 1280
)

var (
	printRed   = color.RGBA{0xff, 0x28, 0x28, 0xff}
	printBar   = color.RGBA{0x1b, 0x1f, 0x24, 0xff}
	printInk   = color.RGBA{0x11, 0x11, 0x11, 0xff}
	printWhite = color.RGBA{0xff, 0xff, 0xff, 0xff}
)

// Mark is a red box drawn on a print: Box is [x1, y1, x2, y2] in 0-1000 over the image.
type Mark struct {
	Box   []float64
	Label string
}

// AtaImage is a print kept with the Ata (the note's document): the viewer swaps "imagens/NAME" for it.
type AtaImage struct {
	Name    string `json:"name"`
	DataURL string `json:"dataUrl"`
}

type glyph struct {
	advance, left, top, w, h int
	alpha                    []byte
}

type fontFace map[rune]glyph

var (
	printFacesOnce sync.Once
	printFaces     map[string]fontFace
)

func faces() map[string]fontFace {
	printFacesOnce.Do(func() {
		printFaces = map[string]fontFace{}
		zipped, err := gzip.NewReader(bytes.NewReader(printFontRaw))
		if err != nil {
			panic("print_font.bin: " + err.Error())
		}
		raw, err := io.ReadAll(zipped)
		if err != nil || len(raw) < 4 || string(raw[:3]) != "PF1" {
			panic("print_font.bin: not a font")
		}
		in := bytes.NewReader(raw[4:])
		read := func(into any) {
			if err := binary.Read(in, binary.LittleEndian, into); err != nil {
				panic("print_font.bin: " + err.Error())
			}
		}
		for f := 0; f < int(raw[3]); f++ {
			var size uint8
			read(&size)
			name := make([]byte, size)
			read(name)
			var points uint8
			var count uint16
			read(&points)
			read(&count)
			face := fontFace{}
			for g := 0; g < int(count); g++ {
				var r uint32
				var numbers [5]int16
				read(&r)
				read(&numbers)
				one := glyph{advance: int(numbers[0]), left: int(numbers[1]), top: int(numbers[2]), w: int(numbers[3]), h: int(numbers[4])}
				one.alpha = make([]byte, one.w*one.h)
				read(one.alpha)
				face[rune(r)] = one
			}
			printFaces[string(name)] = face
		}
	})
	return printFaces
}

func (f fontFace) width(text string) int {
	total := 0
	for _, r := range text {
		total += f.of(r).advance
	}
	return total
}

func (f fontFace) of(r rune) glyph {
	if g, ok := f[r]; ok {
		return g
	}
	return glyph{advance: f[' '].advance}
}

// draw writes the text with its pen at x on the baseline y.
func (f fontFace) draw(canvas *image.RGBA, x, y float64, text string, ink color.RGBA) {
	pen := int(math.Round(x))
	base := int(math.Round(y))
	for _, r := range text {
		g := f.of(r)
		for row := 0; row < g.h; row++ {
			for col := 0; col < g.w; col++ {
				if a := g.alpha[row*g.w+col]; a > 0 {
					blend(canvas, pen+g.left+col, base+g.top+row, ink, float64(a)/255)
				}
			}
		}
		pen += g.advance
	}
}

func blend(canvas *image.RGBA, x, y int, ink color.RGBA, alpha float64) {
	if alpha <= 0 || !(image.Point{x, y}.In(canvas.Rect)) {
		return
	}
	alpha = math.Min(1, alpha*float64(ink.A)/255)
	at := canvas.PixOffset(x, y)
	for k, value := range []uint8{ink.R, ink.G, ink.B} {
		canvas.Pix[at+k] = uint8(math.Round(float64(canvas.Pix[at+k])*(1-alpha) + float64(value)*alpha))
	}
	canvas.Pix[at+3] = 255
}

// paint covers the pixels of a shape: `distance` is how far a point is outside it (negative inside); the edge is smoothed over a pixel.
func paint(canvas *image.RGBA, x1, y1, x2, y2 float64, ink color.RGBA, distance func(x, y float64) float64) {
	bounds := canvas.Rect
	for y := max(bounds.Min.Y, int(math.Floor(y1))-1); y <= min(bounds.Max.Y-1, int(math.Ceil(y2))+1); y++ {
		for x := max(bounds.Min.X, int(math.Floor(x1))-1); x <= min(bounds.Max.X-1, int(math.Ceil(x2))+1); x++ {
			if cover := 0.5 - distance(float64(x)+0.5, float64(y)+0.5); cover > 0 {
				blend(canvas, x, y, ink, math.Min(1, cover))
			}
		}
	}
}

// roundedRect is the signed distance to a rectangle with round corners.
func roundedRect(x, y, w, h, radius float64) func(px, py float64) float64 {
	cx, cy, bx, by := x+w/2, y+h/2, w/2, h/2
	radius = math.Min(radius, math.Min(bx, by))
	return func(px, py float64) float64 {
		qx, qy := math.Abs(px-cx)-bx+radius, math.Abs(py-cy)-by+radius
		return math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - radius
	}
}

// rect draws an SVG rect: its fill, then its stroke centered on the edge.
func rect(canvas *image.RGBA, x, y, w, h, radius float64, fill *color.RGBA, stroke color.RGBA, strokeWidth float64) {
	shape := roundedRect(x, y, w, h, radius)
	if fill != nil {
		paint(canvas, x, y, x+w, y+h, *fill, shape)
	}
	if strokeWidth > 0 {
		half := strokeWidth / 2
		paint(canvas, x-half, y-half, x+w+half, y+h+half, stroke, func(px, py float64) float64 { return math.Abs(shape(px, py)) - half })
	}
}

func circle(canvas *image.RGBA, cx, cy, radius float64, ink color.RGBA) {
	paint(canvas, cx-radius, cy-radius, cx+radius, cy+radius, ink, func(px, py float64) float64 { return math.Hypot(px-cx, py-cy) - radius })
}

// arrow is the SVG line with the marker "seta" at its end (markerWidth 5 in stroke widths, the tip 2/10 past the end).
func arrow(canvas *image.RGBA, fx, fy, tx, ty, width float64, ink color.RGBA) {
	length := math.Hypot(tx-fx, ty-fy)
	paint(canvas, math.Min(fx, tx)-width, math.Min(fy, ty)-width, math.Max(fx, tx)+width, math.Max(fy, ty)+width, ink, func(px, py float64) float64 {
		if length == 0 {
			return math.Hypot(px-fx, py-fy) - width/2
		}
		along := math.Max(0, math.Min(1, ((px-fx)*(tx-fx)+(py-fy)*(ty-fy))/(length*length)))
		return math.Hypot(px-(fx+along*(tx-fx)), py-(fy+along*(ty-fy))) - width/2
	})
	if length == 0 {
		return
	}
	ux, uy := (tx-fx)/length, (ty-fy)/length
	nx, ny := -uy, ux
	scale := 5 * width / 10
	corner := func(a, b float64) (float64, float64) {
		return tx + (a-8)*scale*ux + (b-5)*scale*nx, ty + (a-8)*scale*uy + (b-5)*scale*ny
	}
	ax, ay := corner(0, 0)
	bx, by := corner(10, 5)
	cx, cy := corner(0, 10)
	edges := [][4]float64{{ax, ay, bx, by}, {bx, by, cx, cy}, {cx, cy, ax, ay}}
	sign := (bx-ax)*(cy-ay) - (by-ay)*(cx-ax)
	paint(canvas, math.Min(ax, math.Min(bx, cx)), math.Min(ay, math.Min(by, cy)), math.Max(ax, math.Max(bx, cx)), math.Max(ay, math.Max(by, cy)), ink, func(px, py float64) float64 {
		worst := math.Inf(-1)
		for _, e := range edges {
			dx, dy := e[2]-e[0], e[3]-e[1]
			side := ((px-e[0])*dy - (py-e[1])*dx) / math.Hypot(dx, dy)
			if sign < 0 {
				side = -side
			}
			worst = math.Max(worst, side)
		}
		return worst
	})
}

// wrap breaks the text in lines of at most `size` letters, by words (wrap in prints.ts).
func wrap(text string, size int) []string {
	out := []string{}
	line := ""
	for _, word := range strings.Fields(text) {
		next := word
		if line != "" {
			next = line + " " + word
		}
		if len([]rune(next)) > size && line != "" {
			out = append(out, line)
			line = word
		} else {
			line = next
		}
	}
	if line != "" {
		out = append(out, line)
	}
	return out
}

// CaptionBarHeight is the height of the dark bar under a print `width` px wide (captionBarHeight).
func CaptionBarHeight(caption string, width int) int {
	k := float64(width) / printWidth
	return int(math.Round((70 + 26*float64(max(0, len(wrap(caption, 110))-1))) * k))
}

func pictureOf(url string) (image.Image, error) {
	_, data, found := strings.Cut(url, ";base64,")
	if !found {
		return nil, errors.New("a foto não é uma imagem JPEG")
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, err
	}
	picture, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	return picture, nil
}

func jpegOf(picture image.Image) (string, error) {
	var out bytes.Buffer
	if err := jpeg.Encode(&out, picture, &jpeg.Options{Quality: printQuality}); err != nil {
		return "", err
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(out.Bytes()), nil
}

// drawing bounds how many pictures are open at once in the whole server: a 1280×720 photo is ~9 MB while it is drawn (FR-081: 256 MB).
var drawing = make(chan struct{}, 2)

// scaled is the part (sx, sy, sw, sh) of the picture drawn into a new w×h one, each pixel the mean of what it covers (or, enlarging, between the
// pixels around it).
func scaled(picture image.Image, sx, sy, sw, sh float64, w, h int) *image.RGBA {
	source := image.NewRGBA(picture.Bounds())
	draw.Draw(source, source.Rect, picture, picture.Bounds().Min, draw.Src)
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	bounds := source.Rect
	stepX, stepY := sw/float64(w), sh/float64(h)
	if stepX < 1 && stepY < 1 {
		clampTo := func(v, low, high int) int { return min(high-1, max(low, v)) }
		for y := 0; y < h; y++ {
			fy := sy + (float64(y)+0.5)*stepY - 0.5
			y0 := int(math.Floor(fy))
			for x := 0; x < w; x++ {
				fx := sx + (float64(x)+0.5)*stepX - 0.5
				x0 := int(math.Floor(fx))
				dx, dy := fx-float64(x0), fy-float64(y0)
				left, right := clampTo(x0, bounds.Min.X, bounds.Max.X), clampTo(x0+1, bounds.Min.X, bounds.Max.X)
				top, bottom := clampTo(y0, bounds.Min.Y, bounds.Max.Y), clampTo(y0+1, bounds.Min.Y, bounds.Max.Y)
				a, b, c, d := source.PixOffset(left, top), source.PixOffset(right, top), source.PixOffset(left, bottom), source.PixOffset(right, bottom)
				at := out.PixOffset(x, y)
				for k := 0; k < 3; k++ {
					out.Pix[at+k] = uint8(math.Round((float64(source.Pix[a+k])*(1-dx)+float64(source.Pix[b+k])*dx)*(1-dy) + (float64(source.Pix[c+k])*(1-dx)+float64(source.Pix[d+k])*dx)*dy))
				}
				out.Pix[at+3] = 255
			}
		}
		return out
	}
	for y := 0; y < h; y++ {
		top, bottom := sy+float64(y)*stepY, sy+float64(y+1)*stepY
		for x := 0; x < w; x++ {
			left, right := sx+float64(x)*stepX, sx+float64(x+1)*stepX
			var sum [3]float64
			weight := 0.0
			for py := max(bounds.Min.Y, int(math.Floor(top))); py < min(bounds.Max.Y, int(math.Ceil(bottom))); py++ {
				cy := math.Min(bottom, float64(py+1)) - math.Max(top, float64(py))
				for px := max(bounds.Min.X, int(math.Floor(left))); px < min(bounds.Max.X, int(math.Ceil(right))); px++ {
					c := cy * (math.Min(right, float64(px+1)) - math.Max(left, float64(px)))
					if c <= 0 {
						continue
					}
					at := source.PixOffset(px, py)
					for k := 0; k < 3; k++ {
						sum[k] += c * float64(source.Pix[at+k])
					}
					weight += c
				}
			}
			at := out.PixOffset(x, y)
			if weight > 0 {
				for k := 0; k < 3; k++ {
					out.Pix[at+k] = uint8(math.Round(sum[k] / weight))
				}
			}
			out.Pix[at+3] = 255
		}
	}
	return out
}

// CropPhoto is the box (in pixels of a video width×height) of a kept photo of the whole screen, as a JPEG at most 1280 px wide
// (marked-screens.ts, cropOf): the photo is scaled to the video's size first.
func CropPhoto(photo string, box transcribe.Box, width, height int) (string, error) {
	drawing <- struct{}{}
	defer func() { <-drawing }()
	picture, err := pictureOf(photo)
	if err != nil {
		return "", err
	}
	if box.W <= 0 || box.H <= 0 || width <= 0 || height <= 0 {
		return photo, nil
	}
	natural := picture.Bounds()
	// the whole screen, already at most 1280 px wide: the photo as it is
	if box.X <= 0 && box.Y <= 0 && box.W >= width && box.H >= height && natural.Dx() <= cropMax {
		return photo, nil
	}
	scaleX, scaleY := float64(natural.Dx())/float64(width), float64(natural.Dy())/float64(height)
	w := min(cropMax, int(math.Round(float64(box.W)*scaleX)))
	h := int(math.Round(float64(w) * float64(box.H) / float64(box.W)))
	if w <= 0 || h <= 0 {
		return "", fmt.Errorf("a área %v não cabe na foto", box)
	}
	return jpegOf(scaled(picture, float64(natural.Min.X)+float64(box.X)*scaleX, float64(natural.Min.Y)+float64(box.Y)*scaleY, float64(box.W)*scaleX, float64(box.H)*scaleY, w, h))
}

// PhotoGray is the mean and the spread of the gray of a photo, on its 48×36 signature (Shot.signature, screen-check.ts grayOf).
func PhotoGray(photo string) (float64, float64, error) {
	drawing <- struct{}{}
	defer func() { <-drawing }()
	picture, err := pictureOf(photo)
	if err != nil {
		return 0, 0, err
	}
	b := picture.Bounds()
	small := scaled(picture, float64(b.Min.X), float64(b.Min.Y), float64(b.Dx()), float64(b.Dy()), 48, 36)
	values := make([]float64, 0, 48*36)
	for i := 0; i < len(small.Pix); i += 4 {
		values = append(values, math.Round((float64(small.Pix[i])+float64(small.Pix[i+1])+float64(small.Pix[i+2]))/3))
	}
	mean := 0.0
	for _, v := range values {
		mean += v
	}
	mean /= float64(len(values))
	variance := 0.0
	for _, v := range values {
		variance += (v - mean) * (v - mean)
	}
	return mean, math.Sqrt(variance / float64(len(values))), nil
}

func validMark(m Mark) bool {
	if len(m.Box) != 4 {
		return false
	}
	for _, v := range m.Box {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

// RenderPrint draws the print (annotatedSvg and renderPrint): the photo 1280 px wide, the marks over it and the caption bar below, as a
// JPEG data URL.
func RenderPrint(photo string, marks []Mark, caption string) (string, error) {
	drawing <- struct{}{}
	defer func() { <-drawing }()
	picture, err := pictureOf(photo)
	if err != nil {
		return "", errors.New("Não deu para abrir o quadro do vídeo.")
	}
	natural := picture.Bounds()
	if natural.Dx() == 0 || natural.Dy() == 0 {
		return "", errors.New("Não deu para abrir o quadro do vídeo.")
	}
	width := printWidth
	height := max(1, int(math.Round(float64(width)*float64(natural.Dy())/float64(natural.Dx()))))
	bar := CaptionBarHeight(caption, width)
	canvas := image.NewRGBA(image.Rect(0, 0, width, height+bar))
	draw.Draw(canvas, canvas.Rect, image.NewUniform(printWhite), image.Point{}, draw.Src)
	draw.Draw(canvas, image.Rect(0, 0, width, height), scaled(picture, float64(natural.Min.X), float64(natural.Min.Y), float64(natural.Dx()), float64(natural.Dy()), width, height), image.Point{}, draw.Src)
	k := float64(width) / printWidth
	fw, fh := float64(width), float64(height)
	inside := func(v float64) float64 { return math.Min(1000, math.Max(0, v)) }
	valid := []Mark{}
	for _, m := range marks {
		if validMark(m) {
			valid = append(valid, m)
		}
	}
	taken := [][4]float64{}
	hits := func(r [4]float64) bool {
		for _, t := range taken {
			if r[0] < t[2] && r[2] > t[0] && r[1] < t[3] && r[3] > t[1] {
				return true
			}
		}
		return false
	}
	rects := make([][4]float64, len(valid))
	for i, m := range valid {
		a, b, c, d := inside(m.Box[0]), inside(m.Box[1]), inside(m.Box[2]), inside(m.Box[3])
		rects[i] = [4]float64{math.Min(a, c) / 1000 * fw, math.Min(b, d) / 1000 * fh, math.Max(a, c) / 1000 * fw, math.Max(b, d) / 1000 * fh}
		taken = append(taken, [4]float64{rects[i][0] - 6*k, rects[i][1] - 6*k, rects[i][2] + 6*k, rects[i][3] + 6*k})
	}
	tint := color.RGBA{255, 40, 40, 20}
	for _, r := range rects {
		rect(canvas, r[0], r[1], math.Max(8*k, r[2]-r[0]), math.Max(8*k, r[3]-r[1]), 6*k, &tint, printRed, 5*k)
	}
	label, seal, cornerSeal, legend := faces()["rotulo"], faces()["selo"], faces()["selo-canto"], faces()["legenda"]
	for index, m := range valid {
		x1, y1, x2, y2 := rects[index][0], rects[index][1], rects[index][2], rects[index][3]
		n := fmt.Sprint(index + 1)
		lines := wrap(m.Label, 30)
		longest := 1
		for _, line := range lines {
			longest = max(longest, len([]rune(line)))
		}
		w := math.Min(380, 30+9.4*float64(longest)) * k
		h := (16 + 22*float64(max(1, len(lines)))) * k
		clampX := func(x float64) float64 { return math.Max(0, math.Min(math.Max(10*k, x), fw-w-10*k)) }
		clampY := func(y float64) float64 { return math.Max(0, math.Min(math.Max(10*k, y), fh-h-10*k)) }
		spots := [][2]float64{
			{clampX(x1), clampY(y2 + 40*k)}, {clampX(x1), clampY(y1 - 40*k - h)}, {clampX(x2 + 40*k), clampY(y1)}, {clampX(x1 - 40*k - w), clampY(y1)},
			{clampX(x1), clampY(y2 + 110*k)}, {clampX(x1), clampY(y1 - 110*k - h)}, {clampX(x2 + 40*k), clampY(y2 + 20*k)}, {clampX(x1 - 40*k - w), clampY(y2 + 20*k)},
		}
		for i := 0; i < 24; i++ {
			spots = append(spots, [2]float64{clampX(x1 + (-300+float64(i%6)*120)*k), clampY(y1 + (-200+float64(i/6)*120)*k)})
		}
		lx, ly := spots[0][0], spots[0][1]
		for _, spot := range spots {
			r := [4]float64{spot[0] - 18*k, spot[1] - 18*k, spot[0] + w + 4*k, spot[1] + h + 4*k}
			if !hits(r) && !(r[0] < x2 && r[2] > x1 && r[1] < y2 && r[3] > y1) {
				lx, ly = spot[0], spot[1]
				break
			}
		}
		taken = append(taken, [4]float64{lx - 18*k, ly - 18*k, lx + w + 4*k, ly + h + 4*k})
		tx := math.Min(math.Max(lx+w/2, x1+6*k), x2-6*k)
		ty := ly + h/2
		if ly+h/2 < y1 {
			ty = y1 - 4*k
		} else if ly > y2 {
			ty = y2 + 4*k
		}
		fx := lx + w/2
		if lx+w/2 < x1 {
			fx = lx + w
		} else if lx+w/2 > x2 {
			fx = lx
		}
		fy := ly + h/2
		if ly+h/2 < y1 {
			fy = ly + h
		} else if ly > y2 {
			fy = ly
		}
		arrow(canvas, fx, fy, tx, ty, 4*k, printRed)
		white := printWhite
		rect(canvas, lx, ly, w, h, 8*k, &white, printRed, 3*k)
		circle(canvas, lx, ly, 16*k, printRed)
		seal.draw(canvas, lx-float64(seal.width(n))/2, ly+6*k, n, printWhite)
		circle(canvas, x2, y1, 13*k, printRed)
		cornerSeal.draw(canvas, x2-float64(cornerSeal.width(n))/2, y1+5*k, n, printWhite)
		for i, line := range lines {
			label.draw(canvas, lx+18*k, ly+(30+22*float64(i))*k, line, printInk)
		}
	}
	draw.Draw(canvas, image.Rect(0, height, width, height+bar), image.NewUniform(printBar), image.Point{}, draw.Src)
	for i, line := range wrap(caption, 110) {
		legend.draw(canvas, 18*k, fh+(34+26*float64(i))*k, line, printWhite)
	}
	return jpegOf(canvas)
}
