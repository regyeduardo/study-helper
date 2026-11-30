package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Spec 010 US4 (FR-013, FR-014, FR-017): Cookie-independent OAuth state & exchange codes,
// dynamic SameSite policy, and short-lived HMAC tickets for WebSocket (/v1/live) and Media Range streams.

const (
	exchangeTTLBrowser    = 60 * time.Second
	exchangeTTLStandalone = 120 * time.Second
	liveTicketTTL         = 30 * time.Second
	mediaTicketTTL        = 15 * time.Minute
)

// sessionSameSite returns SameSite=None on cross-host HTTPS (study.ryns.me <-> api.study.ryns.me)
// and SameSite=Lax on same-host or local HTTP setups.
func (srv *Server) sessionSameSite() http.SameSite {
	if !srv.cfg.SecureCookies {
		return http.SameSiteLaxMode
	}
	appU, err1 := url.Parse(srv.cfg.AppOrigin)
	pubU, err2 := url.Parse(srv.cfg.PublicURL)
	if err1 == nil && err2 == nil && appU.Hostname() != "" && pubU.Hostname() != "" && !strings.EqualFold(appU.Hostname(), pubU.Hostname()) {
		return http.SameSiteNoneMode
	}
	return http.SameSiteLaxMode
}

func (srv *Server) saveOAuthState(state, verifier, returnTo, clientMode string) error {
	if clientMode != "standalone" {
		clientMode = "browser"
	}
	now := srv.cfg.Now().UTC()
	_, err := srv.db.Exec(
		`INSERT INTO oauth_states (state, verifier, return_to, client_mode, expires_at) VALUES (?, ?, ?, ?, ?)`,
		state, verifier, safeReturn(returnTo), clientMode, stamp(now.Add(loginWindow)),
	)
	return err
}

func (srv *Server) consumeOAuthState(state string) (verifier, returnTo, clientMode string, ok bool) {
	if strings.TrimSpace(state) == "" {
		return "", "", "", false
	}
	now := stamp(srv.cfg.Now().UTC())
	tx, err := srv.db.Begin()
	if err != nil {
		return "", "", "", false
	}
	defer tx.Rollback()
	var expiresAt string
	err = tx.QueryRow(`SELECT verifier, return_to, client_mode, expires_at FROM oauth_states WHERE state = ?`, state).Scan(&verifier, &returnTo, &clientMode, &expiresAt)
	if err != nil {
		return "", "", "", false
	}
	if _, err := tx.Exec(`DELETE FROM oauth_states WHERE state = ?`, state); err != nil {
		return "", "", "", false
	}
	if err := tx.Commit(); err != nil {
		return "", "", "", false
	}
	if expiresAt <= now {
		return "", "", "", false
	}
	return verifier, safeReturn(returnTo), clientMode, true
}

func (srv *Server) createAuthExchangeCode(userID, deviceID, sessionToken, clientMode string) (string, error) {
	if clientMode != "standalone" {
		clientMode = "browser"
	}
	code := randomToken(32)
	sealed, err := srv.seal(sessionToken)
	if err != nil {
		return "", err
	}
	ttl := exchangeTTLBrowser
	if clientMode == "standalone" {
		ttl = exchangeTTLStandalone
	}
	now := srv.cfg.Now().UTC()
	_, err = srv.db.Exec(
		`INSERT INTO auth_exchange_codes (code_hash, user_id, device_id, session_token, expires_at) VALUES (?, ?, ?, ?, ?)`,
		sha256Hex(code), userID, deviceID, sealed, stamp(now.Add(ttl)),
	)
	if err != nil {
		return "", err
	}
	return code, nil
}

// handleAuthExchange exchanges a single-use #auth_code for a persistent deviceToken + 5-min JWT accessToken.
func (srv *Server) handleAuthExchange(w http.ResponseWriter, r *http.Request, _ *Session) {
	w.Header().Set("Cache-Control", "no-store")
	var body struct {
		Code string `json:"code"`
	}
	if !readJSON(r, &body) || strings.TrimSpace(body.Code) == "" {
		fail(w, http.StatusBadRequest, "invalid_or_expired_code", nil)
		return
	}
	codeHash := sha256Hex(strings.TrimSpace(body.Code))
	now := srv.cfg.Now().UTC()
	nowStr := stamp(now)

	tx, err := srv.db.Begin()
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	defer tx.Rollback()
	var sealed, expiresAt string
	err = tx.QueryRow(`SELECT session_token, expires_at FROM auth_exchange_codes WHERE code_hash = ?`, codeHash).Scan(&sealed, &expiresAt)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_or_expired_code", nil)
		return
	}
	if _, err := tx.Exec(`DELETE FROM auth_exchange_codes WHERE code_hash = ?`, codeHash); err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	if expiresAt <= nowStr {
		fail(w, http.StatusBadRequest, "invalid_or_expired_code", nil)
		return
	}
	deviceToken, err := srv.open(sealed)
	if err != nil || deviceToken == "" {
		fail(w, http.StatusBadRequest, "invalid_or_expired_code", nil)
		return
	}
	session, err := srv.sessionOfToken(deviceToken)
	if err != nil || session == nil {
		fail(w, http.StatusBadRequest, "invalid_or_expired_code", nil)
		return
	}
	accessToken := srv.tokens.make(session, now)
	sameSite := srv.sessionSameSite()
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: deviceToken, Path: "/", MaxAge: sessionDays * 24 * 3600, HttpOnly: true, Secure: srv.cfg.SecureCookies, SameSite: sameSite})
	http.SetCookie(w, &http.Cookie{Name: accessCookie, Value: accessToken, Path: "/", MaxAge: int(accessTTL / time.Second), HttpOnly: true, Secure: srv.cfg.SecureCookies, SameSite: sameSite})
	writeJSON(w, http.StatusOK, map[string]any{
		"deviceToken": deviceToken,
		"accessToken": accessToken,
		"expiresIn":   int(accessTTL / time.Second),
	})
}

type ticketClaims struct {
	Kind   string `json:"k"` // live | media
	Sub    string `json:"sub"`
	Device string `json:"dev"`
	FileID string `json:"fid,omitempty"`
	Exp    int64  `json:"exp"`
}

func (srv *Server) signTicket(c ticketClaims) string {
	raw, _ := json.Marshal(c)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, srv.tokens.key)
	mac.Write([]byte("estudo-ticket:"))
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig
}

func (srv *Server) parseTicket(token, expectedKind string) (*ticketClaims, bool) {
	payload, sig, ok := strings.Cut(token, ".")
	if !ok || payload == "" || sig == "" {
		return nil, false
	}
	mac := hmac.New(sha256.New, srv.tokens.key)
	mac.Write([]byte("estudo-ticket:"))
	mac.Write([]byte(payload))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(want)) {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return nil, false
	}
	var c ticketClaims
	if json.Unmarshal(raw, &c) != nil || c.Kind != expectedKind || c.Sub == "" || c.Device == "" {
		return nil, false
	}
	if srv.cfg.Now().Unix() >= c.Exp {
		return nil, false
	}
	return &c, true
}

func (srv *Server) sessionByDevice(userID, deviceID string) *Session {
	now := stamp(srv.cfg.Now().UTC())
	var session Session
	user, err := scanUser(srv.read.QueryRow(
		`SELECT `+userColumns+`, d.id, COALESCE(d.name, '') FROM devices d JOIN user u ON u.id = d.user_id WHERE d.id = ? AND d.user_id = ? AND d.signed_out_at IS NULL AND d.expires_at > ?`,
		deviceID, userID, now,
	), &session.DeviceID, &session.Device)
	if err != nil {
		return nil
	}
	session.User = user
	return &session
}

func (srv *Server) handleLiveTicket(w http.ResponseWriter, _ *http.Request, s *Session) {
	w.Header().Set("Cache-Control", "no-store")
	exp := srv.cfg.Now().Add(liveTicketTTL).Unix()
	ticket := srv.signTicket(ticketClaims{Kind: "live", Sub: s.User.ID, Device: s.DeviceID, Exp: exp})
	writeJSON(w, http.StatusOK, map[string]any{"ticket": ticket})
}

func (srv *Server) verifyLiveTicket(ticket string) *Session {
	claims, ok := srv.parseTicket(ticket, "live")
	if !ok {
		return nil
	}
	return srv.sessionByDevice(claims.Sub, claims.Device)
}

func (srv *Server) handleMediaTicket(w http.ResponseWriter, r *http.Request, s *Session) {
	w.Header().Set("Cache-Control", "no-store")
	fileID := strings.TrimSpace(r.PathValue("id"))
	if fileID == "" {
		fail(w, http.StatusBadRequest, "invalid_request", nil)
		return
	}
	expTime := srv.cfg.Now().UTC().Add(mediaTicketTTL)
	ticket := srv.signTicket(ticketClaims{Kind: "media", Sub: s.User.ID, Device: s.DeviceID, FileID: fileID, Exp: expTime.Unix()})
	writeJSON(w, http.StatusOK, map[string]any{"ticket": ticket, "expiresAt": stamp(expTime)})
}

func (srv *Server) verifyMediaTicket(ticket, fileID string) *Session {
	claims, ok := srv.parseTicket(ticket, "media")
	if !ok || claims.FileID != fileID {
		return nil
	}
	return srv.sessionByDevice(claims.Sub, claims.Device)
}
