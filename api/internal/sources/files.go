package sources

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

// The text of a file kept in the App, as the app's readUpload reads it (src/lib/generation/inputs.ts and uploads.ts): a PDF by its
// pages, a Word document by its paragraphs (mammoth's raw text), a subtitle without its times, anything else as text.

var (
	mediaExtensions    = set("mp3", "wav", "ogg", "oga", "m4a", "aac", "flac", "opus", "wma", "aiff", "mp4", "webm", "avi", "mkv", "mov", "wmv", "flv", "mpeg", "mpg", "m4v", "3gp")
	subtitleExtensions = set("srt", "vtt", "sbv", "ass", "ssa", "sub")
	timestampLine      = regexp.MustCompile(`^\s*[\d:.,]+\s*-->\s*[\d:.,]+.*$`)
	indexLine          = regexp.MustCompile(`^\s*\d+\s*$`)
	subtitleTag        = regexp.MustCompile(`</?[a-zA-Z][^>]*>|\{[^}]*\}`)
	assEvent           = regexp.MustCompile(`^Dialogue:\s*(?:[^,]*,){9}(.*)$`)
	subtitleHint       = regexp.MustCompile(`(?m)-->|^Dialogue:`)
	assHeaders         = []string{"Format:", "Style:", "ScriptType:", "Title:", "Collisions:", "PlayResX", "PlayResY"}
)

func set(items ...string) map[string]bool {
	out := map[string]bool{}
	for _, item := range items {
		out[item] = true
	}
	return out
}

func extensionOf(name string) string {
	if dot := strings.LastIndex(name, "."); dot >= 0 {
		return strings.ToLower(name[dot+1:])
	}
	return ""
}

// windows1252 are the letters 0x80 to 0x9F of the encoding the browser's "latin1" decoder uses; the rest is Latin-1.
var windows1252 = [32]rune{'€', 0x81, '‚', 'ƒ', '„', '…', '†', '‡', 'ˆ', '‰', 'Š', '‹', 'Œ', 0x8D, 'Ž', 0x8F, 0x90, '‘', '’', '“', '”', '•', '–', '—', '˜', '™', 'š', '›', 'œ', 0x9D, 'ž', 'Ÿ'}

// DecodeText is the text of the bytes: UTF-8 when they are, else windows-1252 (decodeText).
func DecodeText(raw []byte) string {
	if utf8.Valid(raw) {
		return strings.TrimPrefix(string(raw), "\uFEFF")
	}
	out := make([]rune, len(raw))
	for i, b := range raw {
		if b >= 0x80 && b <= 0x9F {
			out[i] = windows1252[b-0x80]
		} else {
			out[i] = rune(b)
		}
	}
	return string(out)
}

func looksLikeText(raw []byte) bool {
	if len(raw) == 0 {
		return true
	}
	sample := raw[:min(len(raw), 4096)]
	if bytes.IndexByte(sample, 0) >= 0 {
		return false
	}
	if utf8.Valid(sample) {
		return true
	}
	printable := 0
	for _, b := range sample {
		if b == 9 || b == 10 || b == 13 || (b >= 32 && b < 127) || b >= 160 {
			printable++
		}
	}
	return float64(printable)/float64(len(sample)) > 0.9
}

// DetectKind is what a file is, by its name and its first bytes (detectKind): pdf, docx, doc_legacy, zip, subtitle, media or text.
func DetectKind(name string, head []byte) string {
	extension := extensionOf(name)
	switch {
	case extension == "pdf" || DecodeText(head[:min(len(head), 5)]) == "%PDF-":
		return "pdf"
	case extension == "docx":
		return "docx"
	case extension == "doc":
		return "doc_legacy"
	case extension == "zip":
		return "zip"
	case subtitleExtensions[extension]:
		return "subtitle"
	case mediaExtensions[extension]:
		return "media"
	case !looksLikeText(head):
		return "media"
	}
	start := []rune(DecodeText(head[:min(len(head), 16000)]))
	if subtitleHint.MatchString(string(start[:min(len(start), 4000)])) {
		return "subtitle"
	}
	return "text"
}

// SubtitleToText is what a subtitle says, without numbers, times, tags and repeats (subtitleToText).
func SubtitleToText(content string) string {
	lines := []string{}
	for _, raw := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(strings.ToUpper(line), "WEBVTT") || indexLine.MatchString(line) || timestampLine.MatchString(line) {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			continue
		}
		header := false
		for _, prefix := range assHeaders {
			header = header || strings.HasPrefix(line, prefix)
		}
		if header {
			continue
		}
		if dialogue := assEvent.FindStringSubmatch(line); dialogue != nil {
			line = strings.ReplaceAll(dialogue[1], `\N`, " ")
		}
		line = strings.TrimSpace(subtitleTag.ReplaceAllString(line, ""))
		if line == "" || (len(lines) > 0 && lines[len(lines)-1] == line) {
			continue
		}
		lines = append(lines, line)
	}
	return strings.TrimSpace(strings.Join(lines, " "))
}

// maxTextFile is the most of a text or a subtitle that is read.
const maxTextFile = 16 << 20

// FileText is the text of a file kept in the App, as readUpload gives it (before "# Conteúdo"); a file without any says so (the app would
// write from nothing).
func FileText(ctx context.Context, name string, file io.ReaderAt, size int64) (string, error) {
	text, err := fileText(ctx, name, file, size)
	if err == nil && strings.TrimSpace(text) == "" {
		return "", said("O arquivo não tem texto que dê pra ler.")
	}
	return text, err
}

func fileText(ctx context.Context, name string, file io.ReaderAt, size int64) (string, error) {
	head := make([]byte, min(size, 16000))
	n, err := file.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	kind := DetectKind(name, head[:n])
	switch kind {
	case "pdf":
		return PDFText(ctx, file, size)
	case "docx":
		return DocxText(file, size)
	case "doc_legacy":
		return "", said("Formato .doc antigo não é suportado — salve como .docx e envie de novo.")
	case "media":
		// the app hears it in the browser; here a media is transcribed only when the note keeps it as one
		return "", said("O arquivo desta nota é áudio ou vídeo num formato que o servidor não reconhece: converta para MP3 ou MP4 e envie de novo.")
	}
	if size > maxTextFile {
		return "", said(tooBigFile)
	}
	raw, err := io.ReadAll(io.NewSectionReader(file, 0, size))
	if err != nil {
		return "", err
	}
	if kind == "subtitle" {
		return SubtitleToText(DecodeText(raw)), nil
	}
	return strings.TrimSpace(DecodeText(raw)), nil
}

// maxDocument is the most of a Word document that is unpacked.
const maxDocument = 16 << 20

// The namespaces of a Word document, by the prefix mammoth names them with.
var docxSpaces = map[string]string{
	"http://schemas.openxmlformats.org/wordprocessingml/2006/main":           "w",
	"http://purl.oclc.org/ooxml/wordprocessingml/main":                       "w",
	"urn:schemas-microsoft-com:vml":                                          "v",
	"http://schemas.openxmlformats.org/markup-compatibility/2006":            "mc",
	"http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing": "wp",
}

// docxReadsInside are the elements mammoth reads the children of (body-reader.js, xmlElementReaders); any other element is left out.
var docxReadsInside = set("w:body", "w:r", "w:hyperlink", "w:tbl", "w:tc", "w:sdtContent", "w:customXml", "w:ins", "w:moveTo", "w:object", "w:smartTag", "w:drawing", "w:pict", "v:roundrect",
	"v:shape", "v:textbox", "w:txbxContent", "v:group", "v:rect", "mc:Fallback")

type docxNode struct {
	name     string
	text     string
	children []*docxNode
}

func (n *docxNode) first(name string) *docxNode {
	for _, child := range n.children {
		if child.name == name {
			return child
		}
	}
	return nil
}

func docxTree(r io.Reader) (*docxNode, error) {
	decoder := xml.NewDecoder(r)
	root := &docxNode{}
	stack := []*docxNode{root}
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return root, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			prefix, ok := docxSpaces[t.Name.Space]
			if !ok {
				prefix = "?"
			}
			node := &docxNode{name: prefix + ":" + t.Name.Local}
			parent := stack[len(stack)-1]
			parent.children = append(parent.children, node)
			stack = append(stack, node)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if current := stack[len(stack)-1]; current.name == "w:t" {
				current.text += string(t)
			}
		}
	}
}

// docxRaw writes the raw text of a node as mammoth's convertElementToRawText does: a paragraph ends with a blank line, a tab is a tab, a
// line break is nothing.
func docxRaw(node *docxNode, out *strings.Builder, carried *[]*docxNode) {
	switch node.name {
	case "w:t":
		out.WriteString(node.text)
	case "w:tab":
		out.WriteString("\t")
	case "w:noBreakHyphen":
		out.WriteString("‑")
	case "w:softHyphen":
		out.WriteString("­")
	case "w:p":
		children := node.children
		if props := node.first("w:pPr"); props != nil {
			if run := props.first("w:rPr"); run != nil && run.first("w:del") != nil {
				// a deleted paragraph mark: what it had goes on in the next paragraph
				*carried = append(*carried, children...)
				return
			}
		}
		if len(*carried) > 0 {
			children = append(*carried, children...)
			*carried = nil
		}
		for _, child := range children {
			docxRaw(child, out, carried)
		}
		out.WriteString("\n\n")
	case "w:tr":
		if props := node.first("w:trPr"); props != nil && props.first("w:del") != nil {
			return
		}
		for _, child := range node.children {
			docxRaw(child, out, carried)
		}
	case "w:sdt":
		if content := node.first("w:sdtContent"); content != nil {
			docxRaw(content, out, carried)
		}
	case "mc:AlternateContent":
		if fallback := node.first("mc:Fallback"); fallback != nil {
			docxRaw(fallback, out, carried)
		}
	default:
		if docxReadsInside[node.name] {
			for _, child := range node.children {
				docxRaw(child, out, carried)
			}
		}
	}
}

// DocxText is the text of a Word document as the app keeps it (docxText): mammoth's raw text, one paragraph per line with a blank line
// between them.
func DocxText(file io.ReaderAt, size int64) (string, error) {
	archive, err := zip.NewReader(file, size)
	if err != nil {
		return "", said("Não deu para abrir o documento do Word: " + err.Error())
	}
	var document *zip.File
	for _, entry := range archive.File {
		if entry.Name == "word/document.xml" {
			document = entry
		}
	}
	if document == nil {
		return "", said("Não deu para abrir o documento do Word: falta word/document.xml.")
	}
	reader, err := document.Open()
	if err != nil {
		return "", said("Não deu para abrir o documento do Word: " + err.Error())
	}
	defer reader.Close()
	limited := &io.LimitedReader{R: reader, N: maxDocument}
	tree, err := docxTree(limited)
	if limited.N <= 0 {
		return "", said(tooBigFile)
	}
	if err != nil {
		return "", said("Não deu para ler o documento do Word: " + err.Error())
	}
	var raw strings.Builder
	var carried []*docxNode
	for _, top := range tree.children {
		if top.name == "w:document" {
			if body := top.first("w:body"); body != nil {
				docxRaw(body, &raw, &carried)
			}
		}
	}
	lines := []string{}
	for _, line := range strings.Split(raw.String(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n\n"), nil
}
