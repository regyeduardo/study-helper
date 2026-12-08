// Package server is the HTTP API of the Estudo backend (spec 003): common rules, sign-in with Google or e-mail and password, and the
// routes of each delivery. Paths, fields and error codes are in English (owner's decision, 2026-11-20).
package server

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/blobs"
	"github.com/regyeduardo/study-helper/api/internal/drive"
	"github.com/regyeduardo/study-helper/api/internal/langs"
	"github.com/regyeduardo/study-helper/api/internal/sources"
	"github.com/regyeduardo/study-helper/api/internal/speech"
)

// GoogleConfig is the Google sign-in done by the server; the URLs are Google's own, replaced by a fake Google in the tests.
type GoogleConfig struct {
	ClientID     string
	ClientSecret string
	AuthURL      string
	TokenURL     string
	JWKSURL      string
	// TokenInfoURL checks an access token the app already holds (sign-in without a second Google screen)
	TokenInfoURL string
	// DriveAboutURL says whose account a Drive-only token is (the app's Drive token carries no e-mail)
	DriveAboutURL string
	// TokenAudiences are other Google clients of the same project whose tokens also open a session (the app's own client)
	TokenAudiences []string
	Issuers        []string
}

// Config is what the service needs from its environment.
type Config struct {
	// AppOrigin is the app's address (https://study.ryns.me): the only origin allowed to call and to change data.
	AppOrigin string
	// PublicURL is this API's address (https://api.study.ryns.me), for the Google redirect.
	PublicURL string
	// AdminEmails are the e-mails of the administration account (a secret, never in the repository).
	AdminEmails []string
	// TokenKey (32 bytes) encrypts the Google refresh tokens and signs the short sign-in cookie.
	TokenKey []byte
	Google   GoogleConfig
	// SecureCookies is false only on a local http setup.
	SecureCookies bool
	Version       string
	Now           func() time.Time
	// HTTPClient talks to Google; the tests give one that reaches the fake Google.
	HTTPClient *http.Client
	// Blobs is where the library's content lives (R2); nil when not configured, and then the App routes answer 503.
	Blobs blobs.Store
	// PartSize is the size of each part of an upload (10 MiB); the tests use a few bytes.
	PartSize int64
	// AI is the app's AI (spec 006): the providers' keys, from the env only.
	AI AIConfig
	// Sources is where a link, a YouTube legenda and a video's title are read (the app's services when empty; T207); the tests give fakes.
	Sources sources.Config
	// PartTimeout bounds the sending of one upload part to the storage (2 minutes when zero); the tests use a few milliseconds.
	PartTimeout time.Duration
	// LanguagesAI, Voice and LeadIn replace, in the tests, the AI that writes the cards, the model voice and the silence before it (spec 004).
	// JobRunner runs a job of the account that has no runner in Go (spec 007, R10b); nil fails it saying so (T207: no Chromium). The
	// tests give a fake, to see that no job falls to it.
	JobRunner func(ctx context.Context, start JobStart) error
	// Generators is how many jobs run at the same time on the server (ESTUDO_GERADORES, 3 when zero); MediaGenerators, how many of them
	// may open the media of their note (ESTUDO_GERADORES_MIDIA, 1 when zero; T190).
	Generators      int
	MediaGenerators int
	// FFmpegPath is the ffmpeg of the thumbnails of the screens ("ffmpeg" when empty; T197).
	FFmpegPath string
	// Logf writes a line to the service's log (log.Printf when nil).
	Logf func(format string, args ...any)
	// ReadDB is the read-only pool of the same database (spec 007, research R5); nil reads from the writing connection, as before.
	ReadDB      *sql.DB
	LanguagesAI langs.Chatter
	Voice       speech.Speaker
	SpeechAI    speech.SpeechAI
	PhonemesURL string
	LeadIn      func([]byte) []byte
}

// DefaultGoogle is Google's real sign-in.
func DefaultGoogle(clientID, clientSecret string) GoogleConfig {
	return GoogleConfig{
		ClientID:      clientID,
		ClientSecret:  clientSecret,
		AuthURL:       "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:      "https://oauth2.googleapis.com/token",
		JWKSURL:       "https://www.googleapis.com/oauth2/v3/certs",
		TokenInfoURL:  "https://oauth2.googleapis.com/tokeninfo",
		DriveAboutURL: "https://www.googleapis.com/drive/v3/about?fields=user(emailAddress,displayName,photoLink,permissionId)",
		Issuers:       []string{"accounts.google.com", "https://accounts.google.com"},
	}
}

// Server holds the database and the settings; Handler gives the routes.
type Server struct {
	db *sql.DB
	// read answers the reads that change nothing (spec 007, R5): the read-only pool, or db itself
	read *sql.DB
	// jobs: the generating in the account that runs here (spec 007, história 2)
	jobs *jobsState
	cfg  Config
	keys *jwksCache
	mu   sync.Mutex
	live *hub
	// one thumbnail extraction of ffmpeg at a time (T197)
	thumbsGate chan struct{}
	// the index of the screens of each video kept in the App, made in the background (T211)
	screenIndexes *screenIndexState
	// the short access tokens, JWT (T210)
	tokens *accessTokens
	// the languages mode (spec 004 / spec 011 / spec 013 / spec 014)
	generator          *langs.Generator
	tts                *speech.TTS
	assessor           *speech.Assessor
	contextAssessor    *langs.ContextAssessor
	conversationEngine *langs.ConversationEngine
	immersionEngine    *langs.ImmersionEngine
	// Google Drive client used exclusively on the server (spec 008, FR-018)
	drive *drive.Client
	// Spec 009: shared tuned AI HTTP client, in-memory model catalog cache, cached aiChoice, and generation metrics recorder
	aiHTTP         *http.Client
	catalog        *ai.ModelCatalogCache
	metrics        *MetricsRecorder
	aiChoiceRaw    string
	aiChoiceCached *aiChoice
	// Spec 010 US3: in-flight YouTube caption delegation waiters
	ytDelegates *ytDelegateHub
}

func New(db *sql.DB, cfg Config) *Server {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 15 * time.Second}
	}
	if cfg.PartSize == 0 {
		cfg.PartSize = 10 << 20
	}
	// spec 007 / spec 012 FR-014: the storage's time goes in Server-Timing while preserving blobs.Presigner
	if cfg.Blobs != nil {
		cfg.Blobs = wrapTimedBlobs(cfg.Blobs)
	}
	srv := &Server{db: db, read: db, cfg: cfg, keys: &jwksCache{}, live: newHub(), jobs: newJobsState(), thumbsGate: newThumbsGate(), screenIndexes: newScreenIndexState(), tokens: newAccessTokens(cfg.TokenKey), ytDelegates: newYTDelegateHub()}
	srv.aiHTTP = &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        128,
			MaxIdleConnsPerHost: 32,
			MaxConnsPerHost:     32,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 15 * time.Second,
			ForceAttemptHTTP2:   true,
		},
	}
	catalogHTTP := srv.aiHTTP
	if len(cfg.AI.Origins) > 0 && cfg.HTTPClient != nil {
		catalogHTTP = cfg.HTTPClient
	}
	srv.catalog = ai.NewModelCatalogCache(catalogHTTP, cfg.AI.Origins, cfg.AI.Keys)
	srv.metrics = newMetricsRecorder(srv)
	srv.drive = drive.NewClient(drive.Config{
		ClientID:     cfg.Google.ClientID,
		ClientSecret: cfg.Google.ClientSecret,
		TokenURL:     cfg.Google.TokenURL,
		HTTP:         cfg.HTTPClient,
		Now:          cfg.Now,
		OnReconnect:  srv.markDriveReconnect,
	})
	if cfg.ReadDB != nil {
		srv.read = cfg.ReadDB
	}
	srv.startLanguages()
	go srv.jobLoop()
	return srv
}

// access says who may call a route: anyone, any signed-in account, or an account freed by a code with "Usar a estrutura do app" on.
type access int

const (
	public access = iota
	signedIn
	appOn
)

type handlerFunc func(w http.ResponseWriter, r *http.Request, s *Session)

// Handler is the whole API, with the common rules in front of every route.
func (srv *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	route := func(pattern string, who access, revokedOK bool, handle handlerFunc) {
		mux.Handle(pattern, srv.rules(who, revokedOK, handle))
	}
	route("GET /v1/health", public, false, srv.health)
	route("GET /v1/me", signedIn, true, srv.me)
	route("POST /v1/auth/password/register", public, false, srv.register)
	route("POST /v1/auth/password/login", public, false, srv.login)
	route("POST /v1/auth/logout", signedIn, true, srv.logout)
	route("GET /v1/auth/google/start", public, false, srv.googleStart)
	route("GET /v1/auth/google/callback", public, false, srv.googleCallback)
	route("POST /v1/auth/exchange", public, false, srv.handleAuthExchange)
	route("POST /v1/live/ticket", signedIn, false, srv.handleLiveTicket)
	route("POST /v1/media/{id}/ticket", appOn, false, srv.handleMediaTicket)
	route("POST /v1/auth/google/token", public, false, srv.googleToken)
	route("POST /v1/code/use", signedIn, false, srv.useCode)
	route("POST /v1/structure", signedIn, false, srv.setStructure)
	route("GET /v1/devices", signedIn, false, srv.devices)
	route("PATCH /v1/devices/{id}", signedIn, false, srv.renameDevice)
	route("DELETE /v1/devices/{id}", signedIn, false, srv.signOutDevice)
	// spec 005: the map is the hierarchy of every signed-in account, with or without the structure; it never touches the storage
	route("GET /v1/library/map", signedIn, false, srv.libraryMap)
	route("GET /v1/library/items/{id}", signedIn, false, srv.getLibraryItem)
	route("PUT /v1/library/items/{id}", signedIn, false, srv.putLibraryItem)
	route("DELETE /v1/library/items/{id}", signedIn, false, srv.deleteLibraryItem)
	route("POST /v1/library/items/batch", signedIn, false, srv.libraryBatch)
	route("POST /v1/library/hierarchy/backup", signedIn, false, srv.hierarchyBackup)
	route("POST /v1/library/hierarchy/done", signedIn, false, srv.hierarchyDone)
	route("GET /v1/live", signedIn, false, srv.liveChannel)
	// spec 006/008: the app's AI config + capabilities; generic proxy closed (FR-014); interactive chats via REST (FR-011)
	route("GET /v1/ai/config", appOn, false, srv.aiConfig)
	route("/v1/ai/{provider}/{path...}", appOn, false, srv.aiProxy)
	route("POST /v1/notes/{id}/tutor", appOn, false, srv.tutorChat)
	route("POST /v1/notes/{id}/map-chat", appOn, false, srv.mapChat)
	route("GET /v1/notes/{id}/stream", appOn, false, srv.getNoteStream)
	route("POST /v1/sources/youtube/delegate/{reqId}", signedIn, false, srv.handleYoutubeDelegateReply)
	// spec 004 / spec 011 / spec 013: the languages mode & Tutor, only with the structure on
	route("GET /v1/languages", appOn, false, srv.listLanguages)
	route("POST /v1/languages", appOn, false, srv.addLanguage)
	route("GET /v1/languages/preferences", appOn, false, srv.getTutorPreferences)
	route("PUT /v1/languages/preferences", appOn, false, srv.putTutorPreferences)
	route("GET /v1/languages/{code}", appOn, false, srv.getLanguage)
	route("GET /v1/languages/{code}/tutor", appOn, false, srv.getTutorSession)
	route("POST /v1/languages/{code}/foundation/complete", appOn, false, srv.completeFoundation)
	route("POST /v1/languages/{code}/callan/answer", appOn, false, srv.answerCallan)
	route("POST /v1/languages/{code}/ear/answer", appOn, false, srv.answerEar)
	route("POST /v1/languages/{code}/conversations", appOn, false, srv.startConversation)
	route("POST /v1/languages/{code}/conversations/{id}/turn", appOn, false, srv.submitConversationTurn)
	route("POST /v1/languages/{code}/immersion/assess", appOn, false, srv.assessImmersion)
	route("POST /v1/languages/{code}/assess-context", appOn, false, srv.assessContext)
	route("GET /v1/languages/{code}/roadmap", appOn, false, srv.getRoadmap)
	route("GET /v1/languages/{code}/review", appOn, false, srv.getReview)
	route("POST /v1/languages/{code}/terms", appOn, false, srv.addTerms)
	route("GET /v1/languages/{code}/terms", appOn, false, srv.listTerms)
	route("DELETE /v1/languages/{code}/terms/{id}", appOn, false, srv.deleteTerm)
	route("POST /v1/languages/{code}/texts", appOn, false, srv.addText)
	route("GET /v1/languages/{code}/texts/{id}", appOn, false, srv.getText)
	route("DELETE /v1/languages/{code}/texts/{id}", appOn, false, srv.deleteText)
	route("POST /v1/languages/{code}/texts/{id}/retry", appOn, false, srv.retryText)
	route("GET /v1/languages/{code}/texts/{id}/progress", appOn, false, srv.getProgress)
	route("PUT /v1/languages/{code}/texts/{id}/progress", appOn, false, srv.putProgress)
	route("POST /v1/languages/{code}/answers", appOn, false, srv.addAnswer)
	route("POST /v1/languages/{code}/texts/{id}/cards/{card}/report", appOn, false, srv.reportCard)
	route("GET /v1/languages/{code}/knowledge", appOn, false, srv.getKnowledge)
	route("POST /v1/speech/tts", appOn, false, srv.speak)
	route("POST /v1/speech/assess", appOn, false, srv.assessSpeech)
	route("GET /v1/speech/recordings/{id}", appOn, false, srv.getRecording)
	// entrega 4: the content kept in the App
	app := func(pattern string, handle handlerFunc) { route(pattern, appOn, false, srv.withBlobs(handle)) }
	app("GET /v1/library/items/{id}/parts/{part...}", srv.getPart)
	app("PUT /v1/library/items/{id}/parts/{part...}", srv.putPart)
	app("DELETE /v1/library/items/{id}/parts/{part...}", srv.deletePart)
	app("POST /v1/library/parts/batch", srv.partsBatch)
	app("GET /v1/library/index", srv.getIndex)
	app("PUT /v1/library/index", srv.putIndex)
	app("POST /v1/library/index/migrate-drive", srv.migrateDriveIndex)
	route("POST /v1/drive/sync", appOn, false, srv.syncDrive)
	app("POST /v1/moves", srv.createMove)
	app("POST /v1/uploads", srv.startUpload)
	app("GET /v1/uploads/{id}", srv.getUpload)
	app("POST /v1/uploads/{id}/presign", srv.presignUploadParts)
	app("PUT /v1/uploads/{id}/parts/{n}", srv.putUploadPart)
	app("POST /v1/uploads/{id}/parts/{n}/confirm", srv.confirmUploadPart)
	app("POST /v1/uploads/{id}/complete", srv.completeUpload)
	app("DELETE /v1/uploads/{id}", srv.abandonUpload)
	app("GET /v1/media/{item}/{media}", srv.getMedia)
	// T197: the thumbnails of the index of the screens, made by ffmpeg here
	app("GET /v1/media/{item}/{media}/thumbs", srv.mediaThumbs)
	// spec 007, história 5: the space used, and what takes the most
	route("GET /v1/space", appOn, false, srv.getSpace)
	route("GET /v1/space/largest", appOn, false, srv.largestItems)
	app("DELETE /v1/media/{item}/{media}", srv.deleteMedia)
	// história 7: the live link of an item in the App; reading it needs no session (shares.go)
	route("GET /v1/shares", signedIn, false, srv.itemLink)
	route("POST /v1/shares", appOn, false, srv.withBlobs(srv.createLink))
	route("PUT /v1/shares/{id}", appOn, false, srv.withBlobs(srv.updateLink))
	route("DELETE /v1/shares/{id}", signedIn, false, srv.stopLink)
	route("PATCH /v1/shares/{id}", signedIn, false, srv.patchLink)
	route("GET /v1/shared/{id}", public, false, srv.withBlobs(srv.sharedContent))
	route("GET /v1/shared/{id}/media/{item}", public, false, srv.withBlobs(srv.sharedMedia))
	// spec 007 (FR-038): the address people copy and agents read: a page made here, .md and .json
	route("GET /s/{ref}", public, false, srv.withBlobs(srv.sharedPage))
	// spec 007/008: generating in the account (100% in Go; obsolete Chromium worker routes removed per FR-016)
	route("POST /v1/jobs", appOn, false, srv.createJob)
	route("GET /v1/jobs", signedIn, false, srv.listJobs)
	route("GET /v1/jobs/{id}", signedIn, false, srv.getJob)
	route("POST /v1/jobs/{id}/cancel", signedIn, false, srv.cancelJob)
	route("POST /v1/jobs/{id}/retry", appOn, false, srv.retryJob)
	route("POST /v1/jobs/{id}/dismiss", signedIn, false, srv.dismissJob)
	route("POST /v1/jobs/{id}/ack", appOn, false, srv.ackJob)
	adminRoute := func(pattern string, handle handlerFunc) { mux.Handle(pattern, srv.adminOnly(handle)) }
	adminRoute("GET /v1/admin/codes", srv.adminCodes)
	adminRoute("POST /v1/admin/codes", srv.adminCreateCode)
	adminRoute("POST /v1/admin/codes/{id}/cancel", srv.adminCancelCode)
	adminRoute("GET /v1/admin/accounts", srv.adminAccounts)
	adminRoute("POST /v1/admin/accounts/{id}/revoke", srv.adminRevoke)
	adminRoute("GET /v1/admin/settings", srv.adminSettings)
	adminRoute("PUT /v1/admin/settings", srv.adminSetSettings)
	adminRoute("GET /v1/admin/ai", srv.adminAI)
	adminRoute("PUT /v1/admin/ai", srv.adminSetAI)
	adminRoute("POST /v1/admin/ai/refresh-catalog", srv.adminRefreshCatalog)
	adminRoute("GET /v1/admin/metrics", srv.adminMetrics)
	adminRoute("GET /v1/admin/metrics/jobs/{jobId}", srv.adminJobMetrics)
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fail(w, http.StatusNotFound, "not_found", nil) }))
	return srv.timed(srv.cors(mux))
}

// cors lets only the app call with its cookie; a preflight is answered here.
// Public read-only /v1/shared/ endpoints also allow credential-less cross-origin reads (e.g. desktop app or local dev).
func (srv *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && origin == srv.cfg.AppOrigin {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Add("Vary", "Origin")
			// the app saves a note's parts with If-Match / If-None-Match and reads the new version from ETag
			h.Set("Access-Control-Expose-Headers", "ETag, X-Estudo-Access-Token")
			if r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE")
				h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Estudo, If-Match, If-None-Match")
				// the app's AI (spec 006) sends the provider's own headers; the keys among them are dropped before the provider
				if strings.HasPrefix(r.URL.Path, "/v1/ai/") {
					if asked := r.Header.Get("Access-Control-Request-Headers"); asked != "" {
						h.Set("Access-Control-Allow-Headers", asked)
					}
				}
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		} else if origin != "" && strings.HasPrefix(r.URL.Path, "/v1/shared/") && (r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", "*")
			h.Add("Vary", "Origin")
			if r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Methods", "GET, HEAD")
				h.Set("Access-Control-Allow-Headers", "Range")
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

var changes = map[string]bool{http.MethodPost: true, http.MethodPut: true, http.MethodPatch: true, http.MethodDelete: true}

// rules are the common rules of the whole API, in this order: a change comes from the app (`X-Estudo: 1` and the app's `Origin`);
// the session; an account whose access was taken away reaches only its "me" and sign-out; the App routes need a freed account with the
// structure on.
func (srv *Server) rules(who access, revokedOK bool, handle handlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if changes[r.Method] && (r.Header.Get("X-Estudo") != "1" || r.Header.Get("Origin") != srv.cfg.AppOrigin) {
			fail(w, http.StatusForbidden, "origin_refused", nil)
			return
		}
		var session *Session
		if who != public {
			found, err := srv.authenticate(w, r)
			if err != nil {
				fail(w, http.StatusInternalServerError, "internal_error", nil)
				return
			}
			if found == nil {
				fail(w, http.StatusUnauthorized, "no_session", nil)
				return
			}
			if found.User.Status == "revoked" && !revokedOK {
				fail(w, http.StatusForbidden, "access_revoked", map[string]any{"deleteAt": found.User.DeleteAt})
				return
			}
			if who == appOn && !structureOn(found.User) {
				fail(w, http.StatusForbidden, "app_disabled", nil)
				return
			}
			session = found
		}
		handle(w, r, session)
	})
}

// structureOn says whether the account is freed by a code with "Usar a estrutura do app" on.
func structureOn(user User) bool { return user.Status == "enabled" && user.AppEnabled }

// adminOf says whether the account is the administration: its e-mail is in ADMIN_EMAILS and was proven (by Google). An e-mail typed
// with a password proves nothing.
func (srv *Server) adminOf(user User) bool {
	if !user.EmailVerified {
		return false
	}
	for _, admin := range srv.cfg.AdminEmails {
		if strings.EqualFold(strings.TrimSpace(admin), user.Email) {
			return true
		}
	}
	return false
}

func (srv *Server) health(w http.ResponseWriter, _ *http.Request, _ *Session) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": srv.cfg.Version})
}
