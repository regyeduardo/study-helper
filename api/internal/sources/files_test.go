package sources

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// T207: the text of a file kept in the App (src/lib/generation/uploads.ts, src/lib/imports/pdf.ts and docx.ts, readUpload), in Go.
// The tables are the ones of src/test/generation/uploads.test.ts.

func TestTheKindOfAFileIsFoundAsTheAppFindsIt(t *testing.T) {
	for _, c := range []struct {
		name  string
		bytes []byte
		kind  string
	}{
		{"a.pdf", []byte("x"), "pdf"},
		{"sem-extensao", []byte("%PDF-1.7"), "pdf"},
		{"a.docx", []byte("x"), "docx"},
		{"a.doc", []byte("x"), "doc_legacy"},
		{"a.zip", []byte("x"), "zip"},
		{"a.srt", []byte("x"), "subtitle"},
		{"a.MP3", []byte("x"), "media"},
		{"a.bin", []byte{0, 1, 2, 3}, "media"},
		{"a.txt", []byte("1\n00:00:01,000 --> 00:00:02,000\nOi"), "subtitle"},
		{"a.md", []byte("# título"), "text"},
	} {
		if got := DetectKind(c.name, c.bytes); got != c.kind {
			t.Errorf("%s: %s, want %s", c.name, got, c.kind)
		}
	}
	if extensionOf("a.b.TXT") != "txt" || extensionOf("semponto") != "" || !looksLikeText(nil) || DecodeText([]byte{0xe9}) != "é" || DecodeText([]byte{0x93, 'a', 0x94}) != "“a”" {
		t.Fatal("helpers")
	}
}

func TestTheTextOfASubtitle(t *testing.T) {
	if got := SubtitleToText("1\r\n00:00:01,000 --> 00:00:02,000\r\n<i>Olá</i>\r\n\r\n2\r\n00:00:02,000 --> 00:00:03,000\r\n<i>Olá</i>\r\n[música]\r\nTudo bem?"); got != "Olá Tudo bem?" {
		t.Fatalf("srt %q", got)
	}
	if got := SubtitleToText("WEBVTT\n\n00:01.000 --> 00:02.000\nPrimeira"); got != "Primeira" {
		t.Fatalf("vtt %q", got)
	}
	if got := SubtitleToText("[Script Info]\nTitle: x\nDialogue: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,{\\an8}Linha\\Ndois"); got != "Linha dois" {
		t.Fatalf("ass %q", got)
	}
}

// docx is a Word document with these paragraphs (a <w:br/> where a paragraph has "\n", a tab where it has "\t"), and a deleted run.
func docx(t *testing.T, paragraphs ...string) []byte {
	t.Helper()
	var body strings.Builder
	for _, p := range paragraphs {
		body.WriteString("<w:p><w:pPr><w:pStyle w:val=\"Normal\"/></w:pPr>")
		for i, line := range strings.Split(p, "\n") {
			if i > 0 {
				body.WriteString("<w:r><w:br/></w:r>")
			}
			for j, piece := range strings.Split(line, "\t") {
				if j > 0 {
					body.WriteString("<w:r><w:tab/></w:r>")
				}
				body.WriteString("<w:r><w:rPr><w:b/></w:rPr><w:t xml:space=\"preserve\">" + piece + "</w:t></w:r>")
			}
		}
		body.WriteString("<w:del><w:r><w:delText>apagado</w:delText></w:r></w:del></w:p>")
	}
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	file, _ := archive.Create("word/document.xml")
	fmt.Fprintf(file, `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>%s<w:tbl><w:tr><w:tc><w:p><w:r><w:t>Célula</w:t></w:r></w:p></w:tc></w:tr></w:tbl><w:sectPr/></w:body></w:document>`, body.String())
	_ = archive.Close()
	return out.Bytes()
}

func TestTheTextOfAWordDocument(t *testing.T) {
	file := docx(t, "Título", "  Primeiro parágrafo, com  espaços ", "", "linha um\nlinha dois", "a\tb")
	got, err := DocxText(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	// mammoth's raw text: a line break inside a paragraph is nothing, the deleted run is left out
	if want := "Título\n\nPrimeiro parágrafo, com  espaços\n\nlinha umlinha dois\n\na\tb\n\nCélula"; got != want {
		t.Fatalf("%q\nwant %q", got, want)
	}
	if _, err := DocxText(bytes.NewReader([]byte("não é zip")), 9); err == nil {
		t.Fatal("a broken document reads")
	}
}

// pdfOf is a PDF with these objects (numbered from 1, the catalog first), with the cross-reference table at the right offsets.
func pdfOf(objects ...string) []byte {
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := []int{}
	for i, object := range objects {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return out.Bytes()
}

func stream(content string, compress bool) string {
	if !compress {
		return fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content)
	}
	var packed bytes.Buffer
	writer := zlib.NewWriter(&packed)
	_, _ = writer.Write([]byte(content))
	_ = writer.Close()
	return fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream", packed.Len(), packed.String())
}

func TestTheTextOfAPDFIsReadLineByLineAndPageByPage(t *testing.T) {
	font := "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>"
	resources := "/Resources << /Font << /F1 4 0 R >> >>"
	file := pdfOf(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 6 0 R] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] "+resources+" /Contents 5 0 R >>",
		font,
		stream("BT /F1 12 Tf 72 720 Td (Ol\\341 mundo) Tj 0 -14 Td [(Segunda) -400 (linha)] TJ ET\nBT /F1 12 Tf 72 690 Td (Pala) Tj 24 0 Td (vra) Tj ET", true),
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] "+resources+" /Contents 7 0 R >>",
		stream("BT /F1 12 Tf 72 720 Td (P\\341gina dois) Tj ET", false),
	)
	got, err := PDFText(context.Background(), bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	if want := "Olá mundo\nSegunda linha\nPalavra\n\nPágina dois"; got != want {
		t.Fatalf("%q\nwant %q", got, want)
	}
	if _, err := PDFText(context.Background(), bytes.NewReader([]byte("%PDF-1.4 quebrado")), 17); err == nil {
		t.Fatal("a broken PDF reads")
	}
}

// onePage is a PDF of one page with that content, and its font /F1 made of these objects (from 4 on; the first one is the font).
func onePage(content string, font ...string) []byte {
	objects := append([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> /XObject << /X1 %d 0 R >> >> /Contents %d 0 R >>", 5+len(font), 4+len(font)),
	}, font...)
	form := "BT /F1 12 Tf 72 600 Td (forma) Tj ET"
	return pdfOf(append(objects, stream(content, true), fmt.Sprintf("<< /Type /XObject /Subtype /Form /BBox [0 0 612 792] /Length %d >>\nstream\n%s\nendstream", len(form), form))...)
}

func TestTheLettersAndTheSpacesOfAPDFAreTheOnesOfPDFJS(t *testing.T) {
	cmap := func(body string) string {
		return stream("/CIDInit /ProcSet findresource begin 12 dict begin begincmap /CMapName /X def 1 begincodespacerange <0000> <FFFF> endcodespacerange "+body+" endcmap CMapName currentdict /CMap defineresource pop end end", true)
	}
	times := "<< /Type /Font /Subtype /Type1 /BaseFont /Times-Roman >>"
	for _, c := range []struct {
		name, content, want string
		font                []string
	}{
		// a standard font comes without widths: the real ones say whether there is a space (a gap of half a letter after "Copyright")
		{"the widths of a standard font", "BT /F1 10 Tf 66.6 725 Td (Copyright) Tj 45.6 0 Td (2007) Tj ET", "Copyright 2007", []string{times}},
		{"a small move is not a space", "BT /F1 10 Tf 66.6 725 Td [(V) 80 (alor)] TJ ET", "Valor", []string{times}},
		{"a font that says its letters (ToUnicode) over its encoding", "BT /F1 12 Tf 72 720 Td <010203> Tj ET", "maçã", []string{
			"<< /Type /Font /Subtype /Type1 /BaseFont /ABCDEF+CM /FirstChar 1 /LastChar 3 /Widths [500 500 500] /Encoding << /Type /Encoding /Differences [1 /g1 /g2 /g3] >> /ToUnicode 5 0 R >>",
			cmap("2 beginbfchar <01> <006D> <02> <0061> endbfchar 1 beginbfrange <03> <03> [<00E700E3>] endbfrange")}},
		{"letters of two bytes", "BT /F1 12 Tf 72 720 Td <000300040005> Tj ET", "abç", []string{
			"<< /Type /Font /Subtype /Type0 /BaseFont /ABCDEF+Arial /Encoding /Identity-H /DescendantFonts [5 0 R] /ToUnicode 6 0 R >>",
			"<< /Type /Font /Subtype /CIDFontType2 /BaseFont /ABCDEF+Arial /DW 500 /W [3 [556 556] 5 5 500] >>",
			cmap("1 beginbfrange <0003> <0004> <0061> endbfrange 1 beginbfchar <0005> <00E7> endbfchar")}},
		{"the letters glued together are written apart", "BT /F1 12 Tf 72 720 Td (\\001m) Tj ET", "fim", []string{
			"<< /Type /Font /Subtype /Type1 /BaseFont /CM /FirstChar 1 /LastChar 1 /Widths [500] /Encoding << /Type /Encoding /Differences [1 /fi] >> >>"}},
		{"the quotes of Windows", "BT /F1 12 Tf 72 720 Td (\\223a\\224 \\226 b) Tj ET", "“a” – b", []string{
			"<< /Type /Font /Subtype /TrueType /BaseFont /Arial /Encoding << /Type /Encoding /BaseEncoding /WinAnsiEncoding /Differences [1 /fi] >> >>"}},
		{"an encoding the reader does not know says nothing", "BT /F1 12 Tf 72 720 Td (\\203e\\203X) Tj ET", "", []string{
			"<< /Type /Font /Subtype /Type0 /BaseFont /Ryumin /Encoding /90ms-RKSJ-H /DescendantFonts [5 0 R] >>", "<< /Type /Font /Subtype /CIDFontType0 /BaseFont /Ryumin >>"}},
		{"a form drawn in the page", "BT /F1 12 Tf 72 720 Td (pagina) Tj ET /X1 Do", "pagina\nforma", []string{times}},
	} {
		file := onePage(c.content, c.font...)
		got, err := PDFText(context.Background(), bytes.NewReader(file), int64(len(file)))
		if err != nil || got != c.want {
			t.Errorf("%s: %q %v, want %q", c.name, got, err, c.want)
		}
	}
}

func TestAFileWithoutTextSaysSo(t *testing.T) {
	image := onePage("q 100 0 0 100 0 0 cm Q", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for name, raw := range map[string][]byte{"scan.pdf": image, "vazio.md": []byte("  \n ")} {
		if _, err := FileText(context.Background(), name, bytes.NewReader(raw), int64(len(raw))); err == nil || err.Error() != "O arquivo não tem texto que dê pra ler." {
			t.Errorf("%s: %v", name, err)
		}
	}
	long := bytes.Repeat([]byte("a "), maxTextFile/2+1)
	if _, err := FileText(context.Background(), "livro.txt", bytes.NewReader(long), int64(len(long))); err == nil || err.Error() != tooBigFile {
		t.Errorf("too long: %v", err)
	}
}

func TestAPDFThatLiesIsReadInALimitedTime(t *testing.T) {
	font := "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"
	lying := pdfOf("<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R 2 0 R] /Count 2000000000 >>", "<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>", font, stream("BT /F1 12 Tf 72 720 Td (uma) Tj ET", true))
	at := time.Now()
	got, err := PDFText(context.Background(), bytes.NewReader(lying), int64(len(lying)))
	if err != nil || !strings.HasPrefix(got, "uma") || time.Since(at) > 5*time.Second {
		t.Fatalf("%.40q %v %v", got, err, time.Since(at))
	}
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := PDFText(stopped, bytes.NewReader(lying), int64(len(lying))); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	// a Word document that unpacks to more than the server reads
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	file, _ := archive.Create("word/document.xml")
	block := bytes.Repeat([]byte(" "), 1<<20)
	for i := 0; i < maxDocument>>20+1; i++ {
		_, _ = file.Write(block)
	}
	_ = archive.Close()
	if _, err := DocxText(bytes.NewReader(out.Bytes()), int64(out.Len())); err == nil || err.Error() != tooBigFile {
		t.Fatalf("bomb: %v", err)
	}
}

func TestTheTextOfAFileIsWhatReadUploadGives(t *testing.T) {
	file := pdfOf(
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		stream("BT /F1 12 Tf 72 720 Td (Limites laterais) Tj ET", true),
	)
	for _, c := range []struct {
		name  string
		bytes []byte
		text  string
		err   string
	}{
		{"aula.pdf", file, "Limites laterais", ""},
		{"aula.docx", docx(t, "Derivadas"), "Derivadas\n\nCélula", ""},
		{"aula.doc", []byte("x"), "", "Formato .doc antigo não é suportado — salve como .docx e envie de novo."},
		{"aula.srt", []byte("1\n00:00:01,000 --> 00:00:02,000\nOi"), "Oi", ""},
		{"aula.md", []byte("  # Notas\n\ntexto  \n"), "# Notas\n\ntexto", ""},
		{"aula.mp3", []byte("ID3"), "", "O arquivo desta nota é áudio ou vídeo num formato que o servidor não reconhece: converta para MP3 ou MP4 e envie de novo."},
	} {
		text, err := FileText(context.Background(), c.name, bytes.NewReader(c.bytes), int64(len(c.bytes)))
		if c.err != "" {
			if err == nil || err.Error() != c.err {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if err != nil || text != c.text {
			t.Errorf("%s: %q %v", c.name, text, err)
		}
	}
}
