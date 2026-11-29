package transcribe

import (
	"bytes"
	"encoding/json"
)

// T208 (FR-081; measured on the 1h30 meeting of 27/11 with 137 marked screens): the photos of the frames read are most of the part
// `transcript` (13.5 of 13.7 MB). Writing it with json.Marshal took about three times its size (the buffer doubles, then is copied),
// and the Ata that read it after (the part as text, then as bytes, then the photos as strings) was killed at 128 MB.

// TranscriptPart is the part `transcript` of a note, the same bytes json.Marshal gives for {"recording", "transcript"}, made with the
// photos copied once, into a buffer of the exact size.
func TranscriptPart(rec Recording, text string) []byte {
	whole := func() []byte {
		out, _ := json.Marshal(map[string]any{"recording": rec, "transcript": text})
		return out
	}
	photos := make([]string, len(rec.Frames))
	frames := append([]Frame(nil), rec.Frames...)
	size := 0
	for i := range frames {
		photos[i], frames[i].Image = frames[i].Image, ""
		if !plainJSON(photos[i]) {
			return whole()
		}
		size += len(photos[i])
	}
	if len(frames) == 0 {
		return whole()
	}
	without := rec
	without.Frames = nil
	bare, _ := json.Marshal(map[string]any{"recording": without, "transcript": text})
	rec.Frames = frames
	skeleton, _ := json.Marshal(map[string]any{"recording": rec, "transcript": text})
	// the frames come in where the two first differ; each empty photo there is, in order, a frame's
	at := 0
	for at < len(bare) && at < len(skeleton) && bare[at] == skeleton[at] {
		at++
	}
	slot := []byte(`"image":""`)
	out := append(make([]byte, 0, len(skeleton)+size), skeleton[:at]...)
	for _, photo := range photos {
		next := bytes.Index(skeleton[at:], slot)
		if next < 0 {
			return whole()
		}
		next += at + len(`"image":"`)
		out = append(out, skeleton[at:next]...)
		out = append(out, photo...)
		at = next
	}
	return append(out, skeleton[at:]...)
}

// plainJSON says whether a text goes into JSON as it is (a data URL of base64 does): no quote, backslash, control or HTML character.
func plainJSON(text string) bool {
	for i := 0; i < len(text); i++ {
		if c := text[i]; c < 0x20 || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' || c >= 0x80 {
			return false
		}
	}
	return true
}

type leanFrame struct {
	At   float64 `json:"at"`
	Text string  `json:"text"`
}

// leanRecording is a Recording whose frames are read without their photos (the decoder skips them, never making the strings).
type leanRecording struct {
	Recording
	Frames []leanFrame `json:"frames,omitempty"`
}

// LeanRecording reads a part `transcript` for the tasks that use what was said and what was read on the screen, never the photos of the
// screen: the recording (nil when there is none) and the text of the transcription (nil when it has none).
func LeanRecording(raw []byte) (*Recording, *string) {
	var part struct {
		Recording  *leanRecording `json:"recording"`
		Transcript *string        `json:"transcript"`
	}
	if json.Unmarshal(raw, &part) != nil {
		return nil, nil
	}
	if part.Recording == nil {
		return nil, part.Transcript
	}
	rec := part.Recording.Recording
	rec.Frames = nil
	for _, frame := range part.Recording.Frames {
		rec.Frames = append(rec.Frames, Frame{At: frame.At, Text: frame.Text})
	}
	return &rec, part.Transcript
}
