package sources

import (
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
)

// The letters of a PDF's fonts, as pdf.js takes them: the font's own table (ToUnicode) first, else its encoding; a font of two bytes
// without that table says nothing (its codes are glyphs, not letters; the app's pdf.js has no table for them either). The widths say how far each letter moves the pen.

const maxCMap = 4 << 20

// pdfFont is what a font says of its letters: their text and how far each moves the pen.
type pdfFont struct {
	encoding  pdf.TextEncoding
	toUnicode map[int]string
	twoByte   bool
	windows   bool
	first     int
	widths    []float64
	cid       map[int]float64
	standard  *[95]float64
	missing   float64
	letters   map[int]string
}

func newPDFFont(value pdf.Value) *pdfFont {
	font := pdf.Font{V: value}
	out := &pdfFont{missing: 500, letters: map[int]string{}}
	encoding := value.Key("Encoding")
	if table := value.Key("ToUnicode"); table.Kind() == pdf.Stream {
		out.toUnicode = readToUnicode(table)
	}
	if value.Key("Subtype").Name() == "Type0" {
		out.twoByte = true
		out.wide(value.Key("DescendantFonts").Index(0))
		return out
	}
	out.encoding = font.Encoder()
	base := encoding.Key("BaseEncoding").Name()
	out.windows = encoding.Kind() == pdf.Dict && (base == "" || base == "WinAnsiEncoding")
	widths := value.Key("Widths")
	if widths.Kind() != pdf.Array {
		out.standard = standardFont(value.Key("BaseFont").Name())
		if strings.Contains(value.Key("BaseFont").Name(), "Courier") {
			out.missing = 600
		}
		return out
	}
	out.first = int(value.Key("FirstChar").Int64())
	for i := 0; i < widths.Len() && i < 65536; i++ {
		out.widths = append(out.widths, widths.Index(i).Float64())
	}
	out.missing = value.Key("FontDescriptor").Key("MissingWidth").Float64()
	return out
}

// wide takes the widths of a font of two bytes (DW and W).
func (f *pdfFont) wide(descendant pdf.Value) {
	f.missing = 1000
	if dw := descendant.Key("DW"); dw.Kind() == pdf.Integer || dw.Kind() == pdf.Real {
		f.missing = dw.Float64()
	}
	f.cid = map[int]float64{}
	w := descendant.Key("W")
	for i := 0; i+1 < w.Len() && len(f.cid) < 65536; {
		start := int(w.Index(i).Int64())
		if list := w.Index(i + 1); list.Kind() == pdf.Array {
			for j := 0; j < list.Len() && j < 65536; j++ {
				f.cid[start+j] = list.Index(j).Float64()
			}
			i += 2
			continue
		}
		if i+2 >= w.Len() {
			return
		}
		end, width := int(w.Index(i+1).Int64()), w.Index(i+2).Float64()
		for code := start; code <= end && code-start < 65536; code++ {
			f.cid[code] = width
		}
		i += 3
	}
}

// standardFont is the widths of the standard font of that name (Arial is Helvetica; anything else with serifs is Times), nil for Courier.
func standardFont(name string) *[95]float64 {
	lower := strings.ToLower(name)
	bold := strings.Contains(lower, "bold")
	italic := strings.Contains(lower, "italic") || strings.Contains(lower, "oblique")
	family := "Helvetica"
	switch {
	case strings.Contains(lower, "courier"):
		return nil
	case strings.Contains(lower, "times"):
		family = map[[2]bool]string{{false, false}: "Times-Roman", {true, false}: "Times-Bold", {false, true}: "Times-Italic", {true, true}: "Times-BoldItalic"}[[2]bool{bold, italic}]
	case bold:
		family = "Helvetica-Bold"
	}
	widths := standardWidths[family]
	return &widths
}

const (
	accented = "ÀÁÂÃÄÅÇÈÉÊËÌÍÎÏÑÒÓÔÕÖÙÚÛÜÝàáâãäåçèéêëìíîïñòóôõöùúûüýÿ"
	plain    = "AAAAAACEEEEIIIINOOOOOUUUUYaaaaaaceeeeiiiinooooouuuuyy"
)

// plainLetter is an accented letter without its accent: as wide as it.
var plainLetter = func() map[rune]rune {
	out := map[rune]rune{}
	for i, letter := range []rune(accented) {
		out[letter] = rune(plain[i])
	}
	return out
}()

func (f *pdfFont) width(code int) float64 {
	switch {
	case f.twoByte:
		if width, ok := f.cid[code]; ok {
			return width
		}
	case f.standard != nil:
		letter := []rune(f.letter(code))
		if len(letter) == 1 {
			if bare, ok := plainLetter[letter[0]]; ok {
				letter[0] = bare
			}
			if letter[0] >= 32 && letter[0] <= 126 {
				return f.standard[letter[0]-32]
			}
		}
	case f.widths != nil:
		if index := code - f.first; index >= 0 && index < len(f.widths) {
			return f.widths[index]
		}
	}
	return f.missing
}

// letter is the text of a code; "" when the font does not say it.
func (f *pdfFont) letter(code int) string {
	if text, ok := f.letters[code]; ok {
		return text
	}
	text, ok := f.toUnicode[code]
	if !ok {
		text = f.encoded(code)
	}
	text = readable(text)
	if len(f.letters) < 65536 {
		f.letters[code] = text
	}
	return text
}

func (f *pdfFont) encoded(code int) string {
	switch {
	case f.twoByte:
		return ""
	case f.encoding == nil:
		return string(rune(code))
	}
	text := f.encoding.Decode(string([]byte{byte(code)}))
	// a letter the table of differences does not change comes back as its own byte: in Windows it is one of these
	if runes := []rune(text); f.windows && code >= 0x80 && code <= 0x9F && len(runes) == 1 && (runes[0] == rune(code) || runes[0] == utf8.RuneError) {
		return string(windows1252[code-0x80])
	}
	if text == string([]byte{byte(code)}) && code >= 0x80 {
		return string(rune(code))
	}
	return text
}

// apart are the letters pdf.js writes otherwise (normalizeUnicode): the ones glued together, and two signs.
var apart = map[rune]string{0xFB00: "ff", 0xFB01: "fi", 0xFB02: "fl", 0xFB03: "ffi", 0xFB04: "ffl", 0xFB05: "ſt", 0xFB06: "st", 0x00B5: string(rune(0x03BC)), 0x2126: string(rune(0x03A9))}

// readable is the text with the glued letters apart and the odd spaces as spaces, without what is not text (control codes, broken bytes).
func readable(text string) string {
	var out strings.Builder
	for _, r := range text {
		switch {
		case apart[r] != "":
			out.WriteString(apart[r])
		case r == '\t' || r == '\n' || r == '\r' || r == 0xA0 || r == 0x202F || (r >= 0x2000 && r <= 0x200A):
			out.WriteByte(' ')
		case r < 32 || (r >= 0x7F && r < 0xA0) || r == utf8.RuneError || r == 0xFEFF || r == 0x200B:
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

var (
	cmapBlock = regexp.MustCompile(`(?s)begin(bfchar|bfrange)(.*?)endbf(?:char|range)`)
	cmapToken = regexp.MustCompile(`<([0-9A-Fa-f\s]*)>|\[|\]`)
)

// readToUnicode is the table of a font: each code and its text (bfchar and bfrange).
func readToUnicode(stream pdf.Value) (table map[int]string) {
	table = map[int]string{}
	defer func() { _ = recover() }()
	reader := stream.Reader()
	defer reader.Close()
	raw, _ := io.ReadAll(io.LimitReader(reader, maxCMap))
	for _, block := range cmapBlock.FindAllSubmatch(raw, -1) {
		tokens := cmapToken.FindAllSubmatch(block[2], -1)
		at := func(i int) string {
			if i >= len(tokens) {
				return ""
			}
			return strings.Join(strings.Fields(string(tokens[i][1])), "")
		}
		if string(block[1]) == "bfchar" {
			for i := 0; i+1 < len(tokens); i += 2 {
				table[hexCode(at(i))] = hexText(at(i+1), 0)
			}
			continue
		}
		for i := 0; i+2 < len(tokens); {
			low, high := hexCode(at(i)), hexCode(at(i+1))
			if string(tokens[i+2][0]) == "[" {
				j := i + 3
				for ; j < len(tokens) && string(tokens[j][0]) != "]"; j++ {
					if code := low + j - i - 3; code <= high {
						table[code] = hexText(at(j), 0)
					}
				}
				i = j + 1
				continue
			}
			for code := low; code <= high && code-low < 65536; code++ {
				table[code] = hexText(at(i+2), code-low)
			}
			i += 3
		}
	}
	return table
}

func hexCode(text string) int {
	code, err := strconv.ParseUint(text, 16, 32)
	if err != nil {
		return -1
	}
	return int(code)
}

// hexText is the text written as UTF-16 in hexadecimal, its last unit moved on by that much.
func hexText(text string, more int) string {
	units := []uint16{}
	for len(text) >= 4 {
		unit, err := strconv.ParseUint(text[:4], 16, 16)
		if err != nil {
			return ""
		}
		units = append(units, uint16(unit))
		text = text[4:]
	}
	if len(units) == 0 {
		unit, err := strconv.ParseUint(text, 16, 16)
		if err != nil {
			return ""
		}
		units = append(units, uint16(unit))
	}
	units[len(units)-1] += uint16(more)
	return string(utf16.Decode(units))
}
