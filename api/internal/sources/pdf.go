package sources

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/ledongthuc/pdf"
)

// The text of a PDF as the app takes it with pdf.js (src/lib/imports/pdf.ts, pdfText): the text of each page, line by line, the pages
// apart by a blank line. pdf.js lays the pieces of text out by where they are drawn; here the same: a piece drawn lower (or back at the
// start) begins a new line, a gap of more than a tenth of the letter's size is a space (pdf.js: TRACKING_SPACE_FACTOR 0.102,
// NEGATIVE_SPACE_FACTOR -0.2). The file itself (the objects, the streams, the fonts and their letters) is read by
// github.com/ledongthuc/pdf, in pure Go.

const (
	spaceFactor    = 0.102
	negativeFactor = -0.2
	formDepth      = 8
	maxPDFPages    = 20000
	maxPDFText     = 8 << 20
)

// matrix is an affine transform [a b c d e f], as PDF writes them.
type matrix [6]float64

var identity = matrix{1, 0, 0, 1, 0, 0}

// times is m then n (m × n).
func (m matrix) times(n matrix) matrix {
	return matrix{
		m[0]*n[0] + m[1]*n[2], m[0]*n[1] + m[1]*n[3],
		m[2]*n[0] + m[3]*n[2], m[2]*n[1] + m[3]*n[3],
		m[4]*n[0] + m[5]*n[2] + n[4], m[4]*n[1] + m[5]*n[3] + n[5],
	}
}

// textState is the state of the drawing that places the text (PDF 32000, 9.3 and 9.4).
type textState struct {
	ctm, tm, tlm                                     matrix
	font                                             *pdfFont
	size, charSpace, wordSpace, scale, leading, rise float64
}

// pageWriter lays the pieces of a page out in lines.
type pageWriter struct {
	page               *pdfRun
	lines              []string
	line               strings.Builder
	started            bool
	lastX, lastY, from float64
}

func (w *pageWriter) newLine() {
	w.lines = append(w.lines, w.line.String())
	w.line.Reset()
}

// show writes a piece drawn at (x, y) with letters of that size, ending at endX.
func (w *pageWriter) show(text string, x, y, size, endX, endY float64) {
	if text == "" {
		return
	}
	size = math.Abs(size)
	if w.started {
		dx, dy := x-w.lastX, y-w.lastY
		switch {
		case math.Abs(dy) > 0.5*size:
			w.newLine()
			w.from = x
		case dx < negativeFactor*size && math.Abs(dx) > 0.5*(w.lastX-w.from):
			w.newLine()
			w.from = x
		case dx > spaceFactor*size:
			current := w.line.String()
			if current != "" && !strings.HasSuffix(current, " ") && !strings.HasPrefix(text, " ") {
				w.line.WriteString(" ")
			}
		}
	} else {
		w.from = x
	}
	w.started = true
	w.page.wrote(len(text))
	w.line.WriteString(text)
	w.lastX, w.lastY = endX, endY
}

func (w *pageWriter) text() string {
	if w.line.Len() > 0 {
		w.newLine()
	}
	return strings.TrimSpace(strings.Join(w.lines, "\n"))
}

func numbers(args []pdf.Value) []float64 {
	out := make([]float64, len(args))
	for i, arg := range args {
		out[i] = arg.Float64()
	}
	return out
}

// pdfRun is the reading of one PDF: what stops it (the cancel, too much text) and why a stream was not read to the end.
type pdfRun struct {
	ctx    context.Context
	text   int
	ops    int
	stop   error
	broken string
}

// stopped is what a reading that has to stop panics with.
type stopped struct{}

func (p *pdfRun) wrote(n int) {
	if p.text += n; p.text > maxPDFText {
		p.stop = said("O PDF tem texto demais para ler no servidor.")
		panic(stopped{})
	}
}

func (p *pdfRun) step() {
	if p.ops++; p.ops%1024 == 0 && p.ctx.Err() != nil {
		p.stop = p.ctx.Err()
		panic(stopped{})
	}
}

// run reads a content stream with its resources, writing its text; a stream the reader cannot follow to the end keeps what it read.
func (p *pdfRun) run(stream, resources pdf.Value, state textState, out *pageWriter, depth int) {
	defer func() {
		if r := recover(); r != nil {
			if _, stop := r.(stopped); stop && depth > 0 {
				panic(r)
			} else if !stop {
				p.broken = fmt.Sprint(r)
			}
		}
	}()
	fonts := map[string]*pdfFont{}
	var saved []textState
	showText := func(raw string) {
		if state.font == nil {
			state.font = newPDFFont(pdf.Value{})
		}
		trm := matrix{state.size * state.scale, 0, 0, state.size, 0, state.rise}.times(state.tm).times(state.ctm)
		size := math.Hypot(trm[2], trm[3])
		advance := 0.0
		step := 1
		if state.font.twoByte {
			step = 2
		}
		var text strings.Builder
		for i := 0; i+step <= len(raw); i += step {
			code := int(raw[i])
			if step == 2 {
				code = code<<8 | int(raw[i+1])
			}
			text.WriteString(state.font.letter(code))
			move := state.font.width(code)/1000*state.size + state.charSpace
			if step == 1 && code == 32 {
				move += state.wordSpace
			}
			advance += move * state.scale
		}
		start := trm
		state.tm = matrix{1, 0, 0, 1, advance, 0}.times(state.tm)
		end := matrix{state.size * state.scale, 0, 0, state.size, 0, state.rise}.times(state.tm).times(state.ctm)
		out.show(text.String(), start[4], start[5], size, end[4], end[5])
	}
	nextLine := func(tx, ty float64) {
		state.tlm = matrix{1, 0, 0, 1, tx, ty}.times(state.tlm)
		state.tm = state.tlm
	}
	pdf.Interpret(stream, func(stack *pdf.Stack, op string) {
		p.step()
		args := make([]pdf.Value, stack.Len())
		for i := len(args) - 1; i >= 0; i-- {
			args[i] = stack.Pop()
		}
		n := numbers(args)
		switch op {
		case "q":
			saved = append(saved, state)
		case "Q":
			if len(saved) > 0 {
				tm, tlm := state.tm, state.tlm
				state = saved[len(saved)-1]
				state.tm, state.tlm = tm, tlm
				saved = saved[:len(saved)-1]
			}
		case "cm":
			if len(n) == 6 {
				state.ctm = matrix(n).times(state.ctm)
			}
		case "BT":
			state.tm, state.tlm = identity, identity
		case "Tc":
			if len(n) == 1 {
				state.charSpace = n[0]
			}
		case "Tw":
			if len(n) == 1 {
				state.wordSpace = n[0]
			}
		case "Tz":
			if len(n) == 1 {
				state.scale = n[0] / 100
			}
		case "TL":
			if len(n) == 1 {
				state.leading = n[0]
			}
		case "Ts":
			if len(n) == 1 {
				state.rise = n[0]
			}
		case "Tf":
			if len(args) == 2 {
				name := args[0].Name()
				if fonts[name] == nil {
					fonts[name] = newPDFFont(resources.Key("Font").Key(name))
				}
				state.font, state.size = fonts[name], n[1]
			}
		case "Td":
			if len(n) == 2 {
				nextLine(n[0], n[1])
			}
		case "TD":
			if len(n) == 2 {
				state.leading = -n[1]
				nextLine(n[0], n[1])
			}
		case "Tm":
			if len(n) == 6 {
				state.tm, state.tlm = matrix(n), matrix(n)
			}
		case "T*":
			nextLine(0, -state.leading)
		case "Tj":
			if len(args) == 1 {
				showText(args[0].RawString())
			}
		case "'":
			if len(args) == 1 {
				nextLine(0, -state.leading)
				showText(args[0].RawString())
			}
		case "\"":
			if len(args) == 3 {
				state.wordSpace, state.charSpace = n[0], n[1]
				nextLine(0, -state.leading)
				showText(args[2].RawString())
			}
		case "TJ":
			if len(args) != 1 {
				return
			}
			for i := 0; i < args[0].Len(); i++ {
				item := args[0].Index(i)
				if item.Kind() == pdf.String {
					showText(item.RawString())
					continue
				}
				state.tm = matrix{1, 0, 0, 1, -item.Float64() / 1000 * state.size * state.scale, 0}.times(state.tm)
			}
		case "Do":
			if len(args) != 1 || depth >= formDepth {
				return
			}
			form := resources.Key("XObject").Key(args[0].Name())
			if form.Kind() != pdf.Stream || form.Key("Subtype").Name() != "Form" {
				return
			}
			inner := state
			if m := form.Key("Matrix"); m.Len() == 6 {
				var placed matrix
				for i := range placed {
					placed[i] = m.Index(i).Float64()
				}
				inner.ctm = placed.times(state.ctm)
			}
			own := form.Key("Resources")
			if own.Kind() != pdf.Dict {
				own = resources
			}
			p.run(form, own, inner, out, depth+1)
		}
	})
}

// pdfFile is the file as the reader takes it: a header of version 2 read as 1.7, and the end at the last %%EOF.
type pdfFile struct {
	file io.ReaderAt
	head []byte
}

func (f pdfFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.file.ReadAt(p, off)
	for i := 0; i < n; i++ {
		if at := off + int64(i); at < int64(len(f.head)) {
			p[i] = f.head[at]
		}
	}
	return n, err
}

func openPDF(file io.ReaderAt, size int64) (*pdf.Reader, error) {
	head := make([]byte, 9)
	if n, _ := file.ReadAt(head, 0); n == 9 && bytes.HasPrefix(head, []byte("%PDF-")) {
		head = []byte("%PDF-1.7\n")
	} else {
		head = nil
	}
	tail := make([]byte, min(size, 2048))
	n, _ := file.ReadAt(tail, size-int64(len(tail)))
	if end := bytes.LastIndex(tail[:n], []byte("%%EOF")); end >= 0 {
		size = size - int64(len(tail)) + int64(end) + 5
	}
	return pdf.NewReader(pdfFile{file: file, head: head}, size)
}

// pages gives each page of the tree in order, with the resources it has or inherits; a tree that goes round is followed to a limit.
func (p *pdfRun) pages(node, resources pdf.Value, depth int, page func(node, resources pdf.Value)) {
	if own := node.Key("Resources"); own.Kind() == pdf.Dict {
		resources = own
	}
	kids := node.Key("Kids")
	if kids.Kind() != pdf.Array {
		page(node, resources)
		return
	}
	for i := 0; i < kids.Len() && depth < formDepth*4; i++ {
		p.step()
		p.pages(kids.Index(i), resources, depth+1, page)
	}
}

// PDFText is the text of a PDF (pdfText): page by page, line by line.
func PDFText(ctx context.Context, file io.ReaderAt, size int64) (text string, err error) {
	run := &pdfRun{ctx: ctx}
	defer func() {
		if r := recover(); r != nil {
			if text, err = "", run.stop; err == nil {
				err = said(fmt.Sprintf("Não deu para ler o PDF: %v", r))
			}
		}
	}()
	reader, err := openPDF(file, size)
	if errors.Is(err, pdf.ErrInvalidPassword) {
		return "", said("O PDF está protegido por senha: não dá para ler o texto dele.")
	}
	if err != nil {
		return "", said("Não deu para abrir o PDF: " + err.Error())
	}
	pages := []string{}
	run.pages(reader.Trailer().Key("Root").Key("Pages"), pdf.Value{}, 0, func(node, resources pdf.Value) {
		if run.stop = ctx.Err(); run.stop != nil || len(pages) >= maxPDFPages {
			panic(stopped{})
		}
		out := &pageWriter{page: run}
		if contents := node.Key("Contents"); contents.Kind() == pdf.Stream || contents.Kind() == pdf.Array {
			run.run(contents, resources, textState{ctm: identity, tm: identity, tlm: identity, scale: 1}, out, 0)
		}
		if run.stop != nil {
			panic(stopped{})
		}
		pages = append(pages, out.text())
	})
	if text = strings.TrimSpace(strings.Join(pages, "\n\n")); text == "" && run.broken != "" {
		return "", said("Não deu para ler o texto do PDF: " + run.broken)
	}
	return text, nil
}
