import { type ReactNode, useMemo, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";

import type { AtaModelId, SourceStorage } from "@/types/domain";
import { AtaModelField } from "@/components/dialogs/AtaPartsDialog";
import { FolderField } from "@/components/dialogs/FolderChooser";
import { goToNew, readingAt } from "@/components/dialogs/go-to-new";
import { AtaStepsField, useAtaSteps } from "@/components/dialogs/AtaSteps";
import {
  MediaAnalysisField,
  useMediaAnalysis,
} from "@/components/dialogs/MediaAnalysisField";
import { ModelPick, useModelChoice } from "@/components/dialogs/ModelPick";
import { WaitStatus } from "@/components/ui/WaitStatus";
import { Dialog } from "@/components/ui/Dialog";
import { Icon } from "@/components/ui/Icon";
import {
  KeepLevelPicker,
  SourceStoragePicker,
} from "@/components/dialogs/SourceStoragePicker";
import type { LitterboxTime } from "@/lib/storage/source-storage";
import { youtubeId } from "@/controllers/sources.controller";
import { ATA_MODELS } from "@/lib/generation/ata";
import type { ContentInput } from "@/lib/generation/inputs";
import { detectKind, extensionOf } from "@/lib/generation/uploads";
import { noteNamed, placeOf } from "@/lib/names";
import { canOptimize, optimizeByDefault } from "@/lib/recording/convert-video";
import { paths } from "@/lib/paths";
import { sideForNew } from "@/lib/storage/combined-repository";
import { defaultStorage, storageOptions } from "@/lib/storage/source-storage";
import { useAccountStore } from "@/stores/account";
import { asNoteJob, useAccountJobsStore } from "@/stores/account-jobs";
import { useGenerationsStore } from "@/stores/generations";
import {
  type Agent,
  defaultKeep,
  type KeepLevel,
  useJobsStore,
} from "@/stores/jobs";
import { useLibraryStore } from "@/stores/library";
import { useSyncStore } from "@/stores/sync";
import { type NewContentForm, type Overlay, useUiStore } from "@/stores/ui";
import { formatBytes } from "@/utils/format";

type Tab = "link" | "file" | "text" | "topic";

type AgentChoice = Agent | "store";

const VIDEO_EXTENSIONS = new Set([
  "mp4",
  "webm",
  "avi",
  "mkv",
  "mov",
  "wmv",
  "flv",
  "mpeg",
  "mpg",
  "m4v",
  "3gp",
]);

const isVideoFile = (file: File | null): boolean =>
  Boolean(
    file &&
      (file.type.startsWith("video/") ||
        VIDEO_EXTENSIONS.has(extensionOf(file.name))),
  );

const TEXT_AGENTS: { id: AgentChoice; label: string; hint: string }[] = [
  {
    id: "lesson",
    label: "Aula",
    hint: "Vira uma aula estruturada; se render mais de uma, o app propõe uma pasta com as aulas.",
  },
  {
    id: "meeting",
    label: "Ata de reunião",
    hint: "Transcrição de reunião vira ata com decisões e encaminhamentos.",
  },
  {
    id: "reading",
    label: "Só guardar para ler",
    hint: "Guarda o texto como veio, sem IA.",
  },
];

const MEDIA_AGENTS: { id: AgentChoice; label: string; hint: string }[] = [
  {
    id: "lesson",
    label: "Aula",
    hint: "Vira uma aula estruturada; se render mais de uma, o app propõe uma pasta com as aulas.",
  },
  {
    id: "meeting",
    label: "Ata de reunião",
    hint: "Transcrição de reunião vira ata com decisões e encaminhamentos.",
  },
  {
    id: "reading",
    label: "Só transcrever",
    hint: "Transcreve o áudio ou vídeo, sem gerar aula nem ata.",
  },
  {
    id: "store",
    label: "Só guardar a mídia",
    hint: "Envia e guarda a mídia, sem transcrever nem gerar nada.",
  },
];

const KEPT_IN_NOTE: Record<Tab, string> = {
  link: "O link fica guardado na nota.",
  text: "O texto fica guardado na nota.",
  topic: "O tema fica guardado na nota.",
  file: "",
};

const WRITTEN_LABEL: Record<Agent, string> = {
  lesson: "Gerando a Aula",
  explanation: "Gerando a Explicação",
  meeting: "Gerando a Ata",
  reading: "Guardado para ler",
};

/** "Mais opções", open from the start when it holds something typed (the window came back filled in). */
function MoreDetails({
  filled,
  children,
}: {
  filled: boolean;
  children: ReactNode;
}) {
  const [open] = useState(filled);
  return <details open={open}>{children}</details>;
}

const ACCEPT =
  ".mp4,.webm,.avi,.mkv,.mov,.mp3,.wav,.ogg,.m4a,.aac,.flac,.opus,.pdf,.docx,.txt,.md,.csv,.json,.xml,.html,.srt,.vtt,.sbv,.ass";

/** `onBack`: after a failure, the same window comes back with everything as it was. */
function GenerationProgress({
  jobId,
  onHide,
  onBack,
}: {
  jobId: string;
  onHide(): void;
  onBack(): void;
}) {
  const accountId = jobId.startsWith("conta:") ? jobId.slice(6) : null;
  const localJob = useJobsStore((state) =>
    accountId ? undefined : state.jobs.find((item) => item.id === jobId),
  );
  const accountJob = useAccountJobsStore((state) =>
    accountId ? state.jobs.find((item) => item.id === accountId) : undefined,
  );
  const job =
    localJob ??
    (accountJob
      ? {
          ...asNoteJob(accountJob, "generation"),
          status:
            accountJob.state === "done"
              ? ("done" as const)
              : accountJob.state === "cancelled"
                ? ("cancelled" as const)
                : accountJob.state === "failed" || accountJob.state === "dismissed"
                  ? ("error" as const)
                  : ("running" as const),
        }
      : undefined);
  const cancelLocal = useJobsStore((state) => state.cancel);
  const cancel = () => {
    if (accountId) {
      void useAccountJobsStore.getState().cancel(accountId).catch(() => undefined);
      return;
    }
    cancelLocal(jobId);
  };
  // spec 007 (FR-060) & spec 012 (FR-013): the same wait as Gerações, with the clock time and "sem travar"; never an invented percentage
  const wait = useGenerationsStore(
    (state) => state.items.find((item) => item.id === jobId)?.wait,
  );
  if (!job) return null;
  return (
    <Dialog
      title={`Lendo “${job.title}”`}
      size="narrow"
      footer={
        job.status === "running" ? (
          <>
            <button className="btn danger" onClick={cancel}>
              Cancelar
            </button>
            <button className="btn" onClick={onHide}>
              Continuar em segundo plano
            </button>
          </>
        ) : job.status === "error" || job.status === "cancelled" ? (
          <>
            <button className="btn quiet" onClick={onHide}>
              Fechar
            </button>
            <button className="btn primary" onClick={onBack}>
              Voltar e tentar de novo
            </button>
          </>
        ) : (
          <button className="btn primary" onClick={onHide}>
            Fechar
          </button>
        )
      }
    >
      <div className="db">
        {job.status === "running" && wait ? (
          <WaitStatus wait={wait} onCancel={cancel} />
        ) : (
          <>
            <div className="bar">
              <i
                style={
                  {
                    "--v": `${Math.round((job.fraction ?? (job.status === "running" ? 0 : 1)) * 100)}%`,
                  } as React.CSSProperties
                }
              />
            </div>
            <div className="progress">
              <div
                className={`step ${job.status === "running" ? "now" : job.status === "error" ? "done failed" : "done"}`}
              >
                {job.status === "running" ? (
                  <Icon name="sync" className="spinning" />
                ) : job.status === "done" ? (
                  <Icon name="check" />
                ) : (
                  <Icon name={job.status === "error" ? "warn" : "x"} />
                )}
                {job.message}
              </div>
            </div>
          </>
        )}
        {job.error && (
          <div className="banner" role="alert">
            <Icon name="warn" />
            <span>{job.error}</span>
          </div>
        )}
        <span className="faint" style={{ fontSize: 12 }}>
          Dá para fechar: o trabalho continua e aparece no canto quando acabar.
        </span>
      </div>
    </Dialog>
  );
}

/** `prefill`: the window as it was when that generation failed ("Tentar de novo" in the corner). */
/** T184: the video sent may become the format of the optimized recording before it is kept or read; only the converted one is kept. */
function OptimizeVideoField({
  on,
  available,
  onToggle,
}: {
  on: boolean;
  available: boolean;
  onToggle(): void;
}) {
  return (
    <button
      type="button"
      className="opt"
      role="checkbox"
      aria-checked={on}
      disabled={!available}
      onClick={onToggle}
    >
      <span className={`check ${on ? "on" : ""}`}>
        {on && <Icon name="check" />}
      </span>
      <span>
        <b>Converter para o formato otimizado</b>
        <span>
          {available
            ? "Fica bem menor, no mesmo formato da gravação do app. Converte neste computador antes de guardar: leva alguns minutos, mais em vídeos longos."
            : "Este navegador não converte vídeo: ele vai como está."}
        </span>
      </span>
    </button>
  );
}

export function NewContentDialog({
  folderId: initialFolder,
  prefill,
}: {
  folderId?: string | null;
  prefill?: NewContentForm;
}) {
  const ui = useUiStore();
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const settings = useLibraryStore((state) => state.index.settings);
  const account = useAccountStore((state) => state.active());
  const usage = useSyncStore((state) => state.usage);
  const startNewContent = useJobsStore((state) => state.startNewContent);
  const dismiss = useJobsStore((state) => state.dismiss);
  const [tab, setTab] = useState<Tab>(prefill?.tab ?? "link");
  const [agent, setAgent] = useState<Agent>(prefill?.agent ?? "lesson");
  const [url, setUrl] = useState(prefill?.url ?? "");
  const [text, setText] = useState(prefill?.text ?? "");
  const [topic, setTopic] = useState(prefill?.topic ?? "");
  const [file, setFile] = useState<File | null>(prefill?.file ?? null);
  const [isMedia, setIsMedia] = useState(prefill?.isMedia ?? false);
  const [keep, setKeep] = useState<KeepLevel | null>(prefill?.keep ?? null);
  const [storage, setStorage] = useState<SourceStorage | null>(
    prefill?.storage ?? null,
  );
  const [litterboxTime, setLitterboxTime] = useState<LitterboxTime>(
    prefill?.litterboxTime ?? "24h",
  );
  const [name, setName] = useState(prefill?.name ?? "");
  const [description, setDescription] = useState(prefill?.description ?? "");
  const [prompt, setPrompt] = useState(prefill?.prompt ?? "");
  const [folderId, setFolderId] = useState<string | null>(
    prefill ? prefill.folderId : (initialFolder ?? null),
  );
  const [jobId, setJobId] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [storeMedia, setStoreMedia] = useState<boolean>(
    prefill?.storeMedia ?? false,
  );
  const [ataModel, setAtaModel] = useState<AtaModelId | null>(
    prefill?.ataModel ?? null,
  );
  // null: what a new file comes with (checked above 200 MB)
  const [optimize, setOptimize] = useState<boolean | null>(
    prefill?.optimize ?? null,
  );
  const input = useRef<HTMLInputElement>(null);

  const driveAvailable = account.kind === "google";
  // the note is born in the App with the structure on, and the file kept with it goes there too
  const inApp = useLibraryStore(
    (state) => sideForNew(state.repo, folderId) === "app",
  );
  // the person's name for the note: one already in the folder is refused here, saying which (FR-021)
  const nameTaken = useLibraryStore((state) =>
    name.trim() ? noteNamed(state.files, folderId, name) : undefined,
  );
  const folders = useLibraryStore((state) => state.folders);
  const room =
    usage && settings.storageLimitBytes
      ? settings.storageLimitBytes - usage.appBytes
      : null;
  const options = useMemo(
    () => (file ? storageOptions(file.size, driveAvailable, room, inApp) : []),
    [file, driveAvailable, room, inApp],
  );
  const media = tab === "file" && Boolean(file) && isMedia;
  const mediaOnly = media && agent === "reading" && storeMedia;
  const transcribeOnly = media && agent === "reading" && !storeMedia;
  const needsTranscription = media && !mediaOnly;
  const writes: Agent =
    tab === "topic" && agent === "lesson" ? "explanation" : agent;
  // under "Registro e arquivo", not keeping the file would be "Só o registro"; for media, 'none' is Mídias, on this computer
  const places = options.filter((option) => isMedia || option.id !== "none");
  const chosen = file
    ? storage &&
      places.find(
        (option) => option.id === storage && option.fits && option.enabled,
      )
      ? storage
      : defaultStorage(driveAvailable || inApp, places)
    : "none";
  const fileReason =
    tab !== "file"
      ? "Só para arquivo e mídia."
      : places.some((option) => option.fits && option.enabled)
        ? null
        : (places.find((option) => option.reason)?.reason ??
          "Não há onde guardar este arquivo.");
  const wanted = mediaOnly ? "arquivo" : (keep ?? defaultKeep(tab, writes));
  // an Ata or media transcription always has an entrada (FR-055)
  const tracelessAllowed = writes !== "meeting" && !transcribeOnly && !mediaOnly;
  const level: KeepLevel =
    !tracelessAllowed && wanted === "sem-rastro"
      ? "registro"
      : wanted === "arquivo" && fileReason
        ? "registro"
        : wanted;
  const isYoutube = Boolean(youtubeId(url));
  // a link (not YouTube), a text or a topic stays in the note: there is nothing to choose of what to keep
  const inNote =
    tab === "text" || tab === "topic" || (tab === "link" && !isYoutube);
  const choosesAtaModel = agent === "meeting" && media;
  // T184: a video sent may first become the optimized recording's format (checked above 200 MB, owner's choice)
  const sendsVideo = media && isVideoFile(file);
  const converts = canOptimize();
  const optimizes =
    sendsVideo && converts && (optimize ?? optimizeByDefault(file!.size));
  // a window that comes back after a failure has the models it had
  const was = (uid: string | undefined, videoWrites = false) => ({
    ...(uid ? { pick: uid } : {}),
    ...(videoWrites && prefill?.models.videoWrites
      ? { videoWrites: true }
      : {}),
  });
  const choices = {
    aula: useModelChoice("aula", media, was(prefill?.models.aula, true)),
    explicacao: useModelChoice(
      "explicacao",
      media,
      was(prefill?.models.explicacao, true),
    ),
    ata: useModelChoice("ata", false, was(prefill?.models.ata)),
  };
  const heardBy = useModelChoice(
    "transcricao",
    false,
    was(prefill?.models.transcricao),
  );
  const writer =
    agent === "reading"
      ? null
      : (tab === "topic" && agent === "lesson") || agent === "explanation"
        ? choices.explicacao
        : agent === "meeting"
          ? choices.ata
          : choices.aula;
  // a YouTube link is a video too: the writer may watch it by the link
  const watchesLink = tab === "link" && isYoutube && Boolean(writer);
  // only a video has the choice; the type is what the store goes by too
  const analyzes = (sendsVideo && Boolean(writer)) || watchesLink;
  // the Ata of a video goes step by step, each step with its model, or all in one call (FR-072)
  const ataOfVideo = analyzes && agent === "meeting" && !watchesLink;
  const analysis = useMediaAnalysis(writer, analyzes, null, {
    ata: ataOfVideo,
    youtube: watchesLink,
    initial: prefill?.analyze,
  });
  // every note of a video goes step by step with the models of its steps (T177): the Ata, the Aula and the Explicação
  const stepByStep = analyzes && !watchesLink && analysis.value === "quadros";
  const steps = useAtaSteps(
    writer ?? choices.ata,
    stepByStep,
    prefill?.steps ?? {},
    agent === "meeting" && ataModel ? ATA_MODELS[ataModel].name : undefined,
    agent === "lesson" ? "aula" : agent === "explanation" ? "explicacao" : undefined,
  );

  const pickFile = async (picked: File | null) => {
    setFile(picked);
    setStorage(null);
    setOptimize(null);
    setSubmitError(null);
    if (!picked) {
      setIsMedia(false);
      setStoreMedia(false);
      return;
    }
    const kind = detectKind(
      picked.name,
      new Uint8Array(await picked.slice(0, 16384).arrayBuffer()),
    );
    const nextMedia = kind === "media";
    setIsMedia(nextMedia);
    if (!nextMedia) setStoreMedia(false);
    if (
      nextMedia &&
      agent === "lesson" &&
      /reuni|meet|call|grava/i.test(picked.name)
    )
      setAgent("meeting");
  };

  const contentInput = (): ContentInput | null => {
    if (tab === "link")
      return /^https?:\/\//.test(url.trim())
        ? { kind: "link", url: url.trim() }
        : null;
    if (tab === "file") return file ? { kind: "file", file } : null;
    if (tab === "text")
      return text.trim().length > 10 ? { kind: "text", text } : null;
    return topic.trim().length > 2 ? { kind: "topic", topic } : null;
  };

  /** Everything the window holds now: a failure brings it back like this. */
  const formNow = (): NewContentForm => ({
    tab,
    agent,
    url,
    text,
    topic,
    file,
    isMedia,
    keep,
    storage,
    litterboxTime,
    name,
    description,
    prompt,
    folderId,
    ataParts: ["resumo"],
    ataModel,
    models: {
      ...(choices.aula.touched ? { aula: choices.aula.pick } : {}),
      ...(choices.explicacao.touched
        ? { explicacao: choices.explicacao.pick }
        : {}),
      ...(choices.ata.touched ? { ata: choices.ata.pick } : {}),
      ...(heardBy.touched ? { transcricao: heardBy.pick } : {}),
      ...(writer?.videoWrites ? { videoWrites: true } : {}),
    },
    ...(analyzes && analysis.sent ? { analyze: analysis.sent } : {}),
    ...(stepByStep ? { steps: steps.sent } : {}),
    ...(optimize !== null ? { optimize } : {}),
    ...(mediaOnly ? { storeMedia: true } : {}),
  });

  const go = async () => {
    if (submitting) return;
    const content = contentInput();
    if (!content) return;
    const retry: Overlay = {
      kind: "new",
      ...(initialFolder !== undefined ? { folderId: initialFolder } : {}),
      prefill: formNow(),
    };
    setSubmitting(true);
    setSubmitError(null);
    try {
      const fileId = await startNewContent(
        {
          agent: writes,
          input: content,
          name,
          description,
          folderId,
          prompt,
          ...(inNote ? {} : { keep: level }),
          storage: !inNote && level === "arquivo" ? chosen : "none",
          litterboxTime,
          ...(choosesAtaModel
            ? ataModel
              ? { ataParts: [], ataModel }
              : { ataParts: ["resumo"] }
            : {}),
          models: {
            write: writer?.model || null,
            transcription: needsTranscription ? heardBy.model || null : null,
            ...(writer?.videoWrites ? { everyStep: true } : {}),
            ...(stepByStep ? { steps: steps.sent } : {}),
          },
          ...(analyzes && analysis.sent ? { analyze: analysis.sent } : {}),
          ...(optimizes ? { optimize: true } : {}),
          ...(mediaOnly ? { transcribe: false } : {}),
        },
        setJobId,
        retry,
      );
      if (!fileId) return;
      // with a note or an entrada open, she stays there: the window closes and a notice offers the new note
      if (readingAt(pathname)) ui.close();
      const notice = mediaOnly
        ? "Mídia guardada"
        : transcribeOnly
          ? "Transcrevendo a mídia"
          : WRITTEN_LABEL[writes];
      goToNew(paths.file(fileId), notice, pathname, (to) => {
        ui.set({ handoffFileId: fileId });
        navigate(to);
      });
    } catch (error) {
      setSubmitError(error instanceof Error ? error.message : String(error));
    } finally {
      setSubmitting(false);
    }
  };

  // back to the window as it was: the failed line leaves the corner
  const back = () => {
    if (jobId) {
      if (jobId.startsWith("conta:")) useGenerationsStore.getState().dismiss(jobId);
      else dismiss(jobId);
    }
    setJobId(null);
  };

  if (jobId)
    return <GenerationProgress jobId={jobId} onHide={ui.close} onBack={back} />;

  const canGo =
    !submitting &&
    !nameTaken &&
    Boolean(contentInput()) &&
    (!writer || writer.ready) &&
    (!needsTranscription || heardBy.ready);
  const tabButton = (
    id: Tab,
    icon: Parameters<typeof Icon>[0]["name"],
    label: string,
  ) => (
    <button
      aria-pressed={tab === id}
      onClick={() => {
        setTab(id);
        setSubmitError(null);
        if (id !== "file") setStoreMedia(false);
      }}
    >
      <Icon name={icon} />
      {label}
    </button>
  );

  const selectedChoice: AgentChoice = mediaOnly ? "store" : agent;
  const agentOptions = media
    ? MEDIA_AGENTS
    : TEXT_AGENTS.filter(
        (item) => !(item.id === "reading" && tab === "link" && isYoutube),
      );
  const pickChoice = (choice: AgentChoice) => {
    setSubmitError(null);
    if (choice === "store") {
      setAgent("reading");
      setStoreMedia(true);
    } else {
      setAgent(choice);
      setStoreMedia(false);
    }
  };
  const primaryLabel = submitting
    ? "Enviando…"
    : mediaOnly
      ? "Guardar mídia"
      : transcribeOnly
        ? "Transcrever"
        : agent === "reading"
          ? "Guardar"
          : agent === "meeting"
            ? "Gerar ata"
            : agent === "explanation" || tab === "topic"
              ? "Gerar explicação"
              : "Gerar aula";

  return (
    <Dialog
      title="Novo conteúdo"
      onClose={ui.close}
      footer={
        <>
          <button className="btn quiet" onClick={ui.close}>
            Cancelar
          </button>
          <button
            className="btn primary"
            disabled={!canGo}
            onClick={() => void go()}
          >
            {primaryLabel}
          </button>
        </>
      }
    >
      <div className="tabs">
        {tabButton("link", "link", "Link")}
        {tabButton("file", "upload", "Arquivo")}
        {tabButton("text", "text", "Texto")}
        {tabButton("topic", "bulb", "Tema")}
        <button onClick={() => ui.open({ kind: "record" })}>
          <Icon name="rec" />
          Gravar reunião
        </button>
      </div>
      <div className="db" style={{ paddingTop: 14 }}>
        {tab === "link" && (
          <>
            <div className="field">
              <label htmlFor="nc-url">Link</label>
              <input
                className="input"
                id="nc-url"
                autoFocus
                value={url}
                onChange={(event) => setUrl(event.target.value)}
                placeholder="https://"
              />
            </div>
            {url.trim() &&
              (isYoutube ? (
                <div className="banner info">
                  <Icon name="info" />
                  <span>
                    Vídeo do YouTube: lido por{" "}
                    {settings.youtube.reader === "gemini"
                      ? "Gemini (até 8 h de vídeo por dia, só vídeo público)"
                      : "youtube-transcript.ai (uso justo, sem garantia)"}
                    .{" "}
                    <button
                      style={{ color: "var(--acc1)" }}
                      onClick={() =>
                        ui.open({ kind: "settings", tab: "links" })
                      }
                    >
                      Trocar
                    </button>
                  </span>
                </div>
              ) : (
                <div className="banner info">
                  <Icon name="info" />
                  <span>
                    A página é lida pelo Jina Reader (grátis, 20 pedidos por
                    minuto).
                  </span>
                </div>
              ))}
          </>
        )}
        {tab === "file" && (
          <>
            <label
              className="drop"
              htmlFor="nc-file"
              onDragOver={(event) => event.preventDefault()}
              onDrop={(event) => (
                event.preventDefault(),
                void pickFile(event.dataTransfer.files[0] ?? null)
              )}
            >
              <Icon name="upload" />
              <b>{file ? file.name : "Escolher arquivo"}</b>
              <span style={{ fontSize: 12.5 }}>
                {file
                  ? `${formatBytes(file.size)} · ${file.type || "arquivo"}`
                  : "PDF, docx, áudio, vídeo, legenda, .md ou .txt"}
              </span>
            </label>
            <input
              ref={input}
              type="file"
              id="nc-file"
              hidden
              accept={ACCEPT}
              onChange={(event) =>
                void pickFile(event.target.files?.[0] ?? null)
              }
            />
            {sendsVideo && (
              <OptimizeVideoField
                on={optimizes}
                available={converts}
                onToggle={() => setOptimize(!optimizes)}
              />
            )}
            {needsTranscription && (
              <ModelPick choice={heardBy} label="Transcrição" />
            )}
          </>
        )}
        {tab === "text" && (
          <div className="field">
            <label htmlFor="nc-text">Texto</label>
            <textarea
              className="input"
              id="nc-text"
              rows={7}
              autoFocus
              value={text}
              onChange={(event) => setText(event.target.value)}
              placeholder="Cole aqui o texto, a ata ou as anotações"
            />
          </div>
        )}
        {tab === "topic" && (
          <>
            <div className="field">
              <label htmlFor="nc-topic">Tema</label>
              <input
                className="input"
                id="nc-topic"
                autoFocus
                value={topic}
                onChange={(event) => setTopic(event.target.value)}
                placeholder="Ex.: juros compostos para iniciantes"
              />
            </div>
            <span className="faint" style={{ fontSize: 12.5 }}>
              Um tema vira uma explicação a fundo.
            </span>
          </>
        )}
        {tab !== "topic" && (
          <div className="field">
            <span className="lab">O que gerar</span>
            <div className="opts" role="radiogroup">
              {agentOptions.map((item) => (
                <button
                  key={item.id}
                  className="opt"
                  role="radio"
                  aria-checked={selectedChoice === item.id}
                  onClick={() => pickChoice(item.id)}
                >
                  <span className="radio" />
                  <span>
                    <b>{item.label}</b>
                    <span>{item.hint}</span>
                  </span>
                </button>
              ))}
            </div>
          </div>
        )}
        {writer && <ModelPick choice={writer} />}
        {analyzes && <MediaAnalysisField analysis={analysis} />}
        {stepByStep && <AtaStepsField steps={steps} />}
        {choosesAtaModel && (
          <AtaModelField model={ataModel} onModel={setAtaModel} />
        )}
        {inNote ? (
          <span className="faint" style={{ fontSize: 12.5 }}>
            {KEPT_IN_NOTE[tab]}
          </span>
        ) : mediaOnly && file ? (
          <SourceStoragePicker
            label="Onde guardar o arquivo"
            sizeBytes={file.size}
            options={places}
            chosen={chosen}
            onChoose={setStorage}
            litterboxTime={litterboxTime}
            onLitterboxTime={setLitterboxTime}
            names={{
              none: {
                name: "Só neste computador",
                description:
                  "Fica em Mídias, neste navegador. A nota toca o vídeo ou o áudio daqui.",
              },
            }}
          />
        ) : (
          (tab !== "file" || file) && (
            <KeepLevelPicker
              level={level}
              onLevel={setKeep}
              traceless={tracelessAllowed}
              fileReason={fileReason}
            >
              {file && (
                <SourceStoragePicker
                  label="Onde guardar o arquivo"
                  sizeBytes={file.size}
                  options={places}
                  chosen={chosen}
                  onChoose={setStorage}
                  litterboxTime={litterboxTime}
                  onLitterboxTime={setLitterboxTime}
                  names={
                    isMedia
                      ? {
                          none: {
                            name: "Só neste computador",
                            description:
                              "Fica em Mídias, neste navegador. A nota toca o vídeo ou o áudio daqui.",
                          },
                        }
                      : undefined
                  }
                />
              )}
            </KeepLevelPicker>
          )
        )}
        {submitError && (
          <div className="banner" role="alert">
            <Icon name="warn" />
            <span>{submitError}</span>
          </div>
        )}
        <div className="two-col">
          <div className="field">
            <label htmlFor="nc-name">Nome (opcional)</label>
            <input
              className="input"
              id="nc-name"
              value={name}
              onChange={(event) => setName(event.target.value)}
              placeholder="Vem da fonte se ficar vazio"
              aria-invalid={nameTaken ? true : undefined}
              aria-describedby={nameTaken ? "nc-name-taken" : undefined}
            />
          </div>
          <div className="field">
            <span className="lab">Pasta</span>
            <FolderField value={folderId} onChange={setFolderId} />
          </div>
        </div>
        {nameTaken && (
          <div className="banner" role="alert" id="nc-name-taken">
            <Icon name="warn" />
            <span>
              Já existe uma nota chamada "{nameTaken.name}"{" "}
              {placeOf(folders, folderId)}. Escolha outro nome ou outra pasta.
            </span>
          </div>
        )}
        <MoreDetails filled={Boolean(prompt.trim() || description.trim())}>
          <summary
            className="muted"
            style={{ fontSize: 13, cursor: "pointer" }}
          >
            Mais opções
          </summary>
          <div style={{ display: "grid", gap: 10, marginTop: 10 }}>
            <div className="field">
              <label htmlFor="nc-desc">Descrição (opcional)</label>
              <input
                className="input"
                id="nc-desc"
                value={description}
                onChange={(event) => setDescription(event.target.value)}
              />
            </div>
            {agent !== "reading" && (
              <div className="field">
                <label htmlFor="nc-prompt">
                  Instrução extra para a IA (opcional)
                </label>
                <textarea
                  className="input"
                  id="nc-prompt"
                  value={prompt}
                  onChange={(event) => setPrompt(event.target.value)}
                  placeholder="Ex.: foque na parte prática"
                />
              </div>
            )}
          </div>
        </MoreDetails>
      </div>
    </Dialog>
  );
}
