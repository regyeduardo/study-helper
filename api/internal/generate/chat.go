package generate

import (
	"context"
	"fmt"
	"strings"
)

// ChatMessage represents a single turn in Tutor or Map mental chat (spec 008, FR-011).
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func formatConversation(contextLabel, contextBody string, messages []ChatMessage) string {
	var b strings.Builder
	if strings.TrimSpace(contextBody) != "" {
		b.WriteString(contextLabel)
		b.WriteString(":\n")
		b.WriteString(head(strings.TrimSpace(contextBody), 48000))
		b.WriteString("\n\n---\n\n")
	}
	b.WriteString("Conversa:\n")
	for _, m := range messages {
		role := "Pessoa"
		if strings.EqualFold(m.Role, "assistant") {
			role = "Assistente"
		}
		fmt.Fprintf(&b, "%s: %s\n", role, strings.TrimSpace(m.Content))
	}
	return b.String()
}

// TutorReply answers a question grounded in the note's text/transcript (FR-011).
func TutorReply(ctx context.Context, ask Chat, noteTitle, noteBody string, messages []ChatMessage) (string, error) {
	system := "Você é um tutor didático em português brasileiro. Responda com clareza, precisão e exemplos práticos usando o conteúdo da nota fornecida como referência principal."
	user := formatConversation("Nota ("+strings.TrimSpace(noteTitle)+")", noteBody, messages)
	return ask(ctx, user, system, 0)
}

// MapChatReply answers a question grounded in a mind map and its parent note (FR-011).
func MapChatReply(ctx context.Context, ask Chat, noteTitle, noteBody, mapSource string, messages []ChatMessage) (string, error) {
	system := "Você ajuda a explorar, esclarecer e expandir um mapa mental em português brasileiro. Baseie-se no mapa mental e na nota de origem."
	combined := strings.TrimSpace(mapSource)
	if strings.TrimSpace(noteBody) != "" {
		combined = "Mapa mental:\n" + combined + "\n\nNota de origem:\n" + head(strings.TrimSpace(noteBody), 32000)
	}
	user := formatConversation("Contexto ("+strings.TrimSpace(noteTitle)+")", combined, messages)
	return ask(ctx, user, system, 0)
}
