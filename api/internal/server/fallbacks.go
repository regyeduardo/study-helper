package server

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207 (FR-084; dono: "escolha nunca cai calada"): what a job asks that the Go cannot make (a note gone, an agent or a model that does
// not exist, a transcription by a model the server has no key for) fails at once saying why, in the app's own words where it has them;
// nothing is spent, and nothing goes to the Chromium.

type jobRunner = func(ctx context.Context, start JobStart) error

const (
	noteGone        = "A nota não está mais lá."
	unreadable      = "O pedido deste trabalho não pôde ser lido; peça de novo."
	ataNoTranscript = "Esta nota não tem transcrição, e a mídia não pôde ser transcrita."
	chooseEngine    = "Escolha um modelo de Transcrição em Configurações › Inteligência artificial › Padrões por uso, ou na hora de gerar."
	mediaNotKept    = "A mídia desta nota não está mais guardada: não dá para transcrever."
	mediaGoingUp    = "A mídia desta nota ainda está subindo: peça de novo quando o envio terminar."
	nothingChosen   = "Escolha as partes da ata ou um modelo de ata."
	noTranscriptYet = "Esta nota não tem transcrição: transcreva a gravação antes."
)

// refused is a job that fails at once with the reason.
func (srv *Server) refused(userID, reason string) jobRunner {
	return func(ctx context.Context, start JobStart) error {
		_, _ = srv.db.Exec(`UPDATE jobs SET device_id = ? WHERE id = ?`, serverDevice, start.ID)
		return srv.jobFailed(start, userID, reason)
	}
}

func unknownAgent(agent string) string {
	return fmt.Sprintf("Pedido inválido: “%s” não é Aula, Explicação nem Ata.", agent)
}

func unknownArtifact(kind string) string {
	return fmt.Sprintf("Pedido inválido: só dá para fazer mapa ou cartões, não “%s”.", kind)
}

func unknownAnalysis(analyze string) string {
	return fmt.Sprintf("Pedido inválido: “%s” não é um jeito de analisar o vídeo.", analyze)
}

func unknownAtaModel(model string) string {
	return fmt.Sprintf("O modelo de ata “%s” não existe.", model)
}

// secondTabRefused says why a recording does not become an Ata or an Aula (secondTabPlan gave nothing).
func (srv *Server) secondTabRefused(userID, fileID, agent string) jobRunner {
	if row, err := findRow(srv.db, userID, fileID); err != nil || row == nil || row.RemovedAt != nil {
		return srv.refused(userID, noteGone)
	}
	if agentPrompt[agent] == "" {
		return srv.refused(userID, unknownAgent(agent))
	}
	return srv.refused(userID, noTranscriptYet)
}

// ataWithoutTranscript says why an Ata has no transcription to be written from (a text, a media not in the App).
func ataWithoutTranscript(kind string) string {
	if kind == "text" {
		return "Esta nota não tem transcrição: a ata é escrita da transcrição de uma gravação."
	}
	return ataNoTranscript
}

// transcriptionTarget is the provider and the model a transcription is made with: the one picked at the time, else the account's
// Transcrição model (or Vídeo e áudio's), as transcriptionOf does.
func (srv *Server) transcriptionTarget(picked string) (string, string) {
	choice := srv.aiChoice()
	if provider, model := choice.target(picked); provider != "" {
		return provider, model
	}
	return choice.target(choice.uidFor("transcricao", "midia"))
}

// whyNotTranscribed is why the Go does not transcribe the note (goTranscriptionFor gave nothing), said before anything is spent.
func (srv *Server) whyNotTranscribed(userID, fileID, picked string) string {
	row, err := findRow(srv.db, userID, fileID)
	switch {
	case err != nil || row == nil || row.RemovedAt != nil:
		return noteGone
	case row.Media != nil && row.Media.Status == "uploading":
		return mediaGoingUp
	case row.Media == nil || row.Media.Status != "stored":
		return mediaNotKept
	}
	provider, model := srv.transcriptionTarget(picked)
	if provider == "" {
		return chooseEngine
	}
	if err := srv.goAI().Hears(transcribe.EngineOf(provider, model)); err != nil {
		return "A transcrição não começou: " + err.Error() + ". Nada foi gasto."
	}
	return "A transcrição não começou no servidor. Nada foi gasto."
}

// transcriptionRun is a transcribeNote in Go; one the Go cannot make fails at once saying why.
func (srv *Server) transcriptionRun(id, userID string, args []json.RawMessage) jobRunner {
	if plan := srv.goTranscriptionOf(id, userID); plan != nil {
		return func(ctx context.Context, start JobStart) error { return srv.runGoTranscription(ctx, start, plan) }
	}
	var fileID, picked string
	if len(args) > 0 {
		_ = json.Unmarshal(args[0], &fileID)
	}
	if len(args) > 2 {
		_ = json.Unmarshal(args[2], &picked)
	}
	return srv.refused(userID, srv.whyNotTranscribed(userID, fileID, picked))
}

// withoutUndefined: an argument the device left undefined goes as {"$indefinido": true} (account-jobs.ts, packArgs); for the Go it is
// null, which the plans read as the app's default (place "home", the note's own instruction).
func withoutUndefined(args []json.RawMessage) []json.RawMessage {
	for i, arg := range args {
		var mark struct {
			Undefined bool `json:"$indefinido"`
		}
		if len(arg) > 0 && arg[0] == '{' && json.Unmarshal(arg, &mark) == nil && mark.Undefined {
			args[i] = json.RawMessage("null")
		}
	}
	return args
}

// hearWith transcribes by the engine of the plan: DeepInfra's own way (Run), else as the app does for that engine (RunEngine).
func hearWith(ctx context.Context, plan *goTranscription, cfg transcribe.Config, media string, volumes *transcribe.Volumes, workdir string) (transcribe.Result, error) {
	if plan.engine.Kind == "" || plan.engine.Kind == "deepinfra" {
		return transcribe.Run(ctx, cfg, media, volumes, workdir)
	}
	return transcribe.RunEngine(ctx, cfg, plan.engine, media, volumes, workdir)
}

// engineName is the engine and the provider a transcription is kept with ("deepinfra" for DeepInfra's own way).
func (plan *goTranscription) engineName() (string, string) {
	if plan.engine.Kind == "" {
		return "deepinfra", "deepinfra"
	}
	return plan.engine.Kind, plan.engine.Provider
}
