package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestGoogleOAuthSucceedsWithoutLoginCookieAndExchangesHashCode(t *testing.T) {
	h := newHarness(t)

	// 1. Start OAuth in standalone mode with a client that drops ALL cookies (simulating iOS Safari ITP / SFSafariViewController)
	noCookieClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := noCookieClient.Get(h.api.URL + "/v1/auth/google/start?return_to=/biblioteca&mode=standalone")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 redirect to Google, got %d", res.StatusCode)
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	googleQuery := loc.Query()
	state := googleQuery.Get("state")
	if state == "" {
		t.Fatalf("missing state param in redirect: %s", loc)
	}

	// 2. Callback WITHOUT any cookies -> must succeed via server-side oauth_states and redirect with #auth_code=...
	h.googleGives("fake-code-ios", googleQuery, claimsFor("ios-sub-1", "iphone@exemplo.com"), "refresh-ios", nil)
	cbRes, err := noCookieClient.Get(h.api.URL + "/v1/auth/google/callback?state=" + url.QueryEscape(state) + "&code=fake-code-ios")
	if err != nil {
		t.Fatal(err)
	}
	cbRes.Body.Close()
	if cbRes.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 from callback, got %d", cbRes.StatusCode)
	}
	cbLoc := cbRes.Header.Get("Location")
	if strings.Contains(cbLoc, "?auth_code=") || strings.Contains(cbLoc, "&auth_code=") {
		t.Fatalf("auth_code MUST NEVER appear in query string: %s", cbLoc)
	}
	idx := strings.Index(cbLoc, "#auth_code=")
	if idx < 0 {
		t.Fatalf("expected #auth_code= fragment in callback redirect, got %s", cbLoc)
	}
	authCode := cbLoc[idx+len("#auth_code="):]
	if authCode == "" {
		t.Fatalf("empty auth_code in redirect: %s", cbLoc)
	}

	// Enable account and app so /v1/media/{id}/ticket (appOn) can also be verified
	_, _ = h.db.Exec(`UPDATE user SET status = 'enabled', app_enabled = 1 WHERE email = 'iphone@exemplo.com'`)

	// 3. Exchange single-use code for deviceToken + accessToken (zero cookies!)
	exBody, _ := json.Marshal(map[string]string{"code": authCode})
	exReq, _ := http.NewRequest(http.MethodPost, h.api.URL+"/v1/auth/exchange", bytes.NewReader(exBody))
	exReq.Header.Set("Content-Type", "application/json")
	exReq.Header.Set("Origin", h.srv.cfg.AppOrigin)
	exReq.Header.Set("X-Estudo", "1")
	exRes, err := noCookieClient.Do(exReq)
	if err != nil {
		t.Fatal(err)
	}
	defer exRes.Body.Close()
	if exRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /v1/auth/exchange, got %d", exRes.StatusCode)
	}
	if !strings.Contains(exRes.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("expected Cache-Control: no-store on exchange response")
	}
	var exOut struct {
		DeviceToken string `json:"deviceToken"`
		AccessToken string `json:"accessToken"`
		ExpiresIn   int    `json:"expiresIn"`
	}
	if err := json.NewDecoder(exRes.Body).Decode(&exOut); err != nil {
		t.Fatal(err)
	}
	if exOut.DeviceToken == "" || exOut.AccessToken == "" || exOut.ExpiresIn != 300 {
		t.Fatalf("unexpected exchange response: %+v", exOut)
	}

	// 4. Reusing the same code must fail (single-use)
	exReq2, _ := http.NewRequest(http.MethodPost, h.api.URL+"/v1/auth/exchange", bytes.NewReader(exBody))
	exReq2.Header.Set("Content-Type", "application/json")
	exReq2.Header.Set("Origin", h.srv.cfg.AppOrigin)
	exReq2.Header.Set("X-Estudo", "1")
	exRes2, err := noCookieClient.Do(exReq2)
	if err != nil {
		t.Fatal(err)
	}
	exRes2.Body.Close()
	if exRes2.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on code replay, got %d", exRes2.StatusCode)
	}

	// 5. Authenticate via Authorization: Bearer <accessToken> (fast path, zero cookies)
	meReq, _ := http.NewRequest(http.MethodGet, h.api.URL+"/v1/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+exOut.AccessToken)
	meRes, err := noCookieClient.Do(meReq)
	if err != nil {
		t.Fatal(err)
	}
	meRes.Body.Close()
	if meRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /v1/me with Bearer accessToken, got %d", meRes.StatusCode)
	}

	// 6. Authenticate via Authorization: Bearer <deviceToken> -> renews JWT in X-Estudo-Access-Token
	meReq2, _ := http.NewRequest(http.MethodGet, h.api.URL+"/v1/me", nil)
	meReq2.Header.Set("Authorization", "Bearer "+exOut.DeviceToken)
	meRes2, err := noCookieClient.Do(meReq2)
	if err != nil {
		t.Fatal(err)
	}
	meRes2.Body.Close()
	if meRes2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /v1/me with Bearer deviceToken, got %d", meRes2.StatusCode)
	}
	if renewed := meRes2.Header.Get("X-Estudo-Access-Token"); renewed == "" {
		t.Fatalf("expected X-Estudo-Access-Token header when authenticating with deviceToken")
	}

	// 7. Issue live ticket & media ticket using Bearer auth
	ltReq, _ := http.NewRequest(http.MethodPost, h.api.URL+"/v1/live/ticket", nil)
	ltReq.Header.Set("Authorization", "Bearer "+exOut.AccessToken)
	ltReq.Header.Set("Origin", h.srv.cfg.AppOrigin)
	ltReq.Header.Set("X-Estudo", "1")
	ltRes, err := noCookieClient.Do(ltReq)
	if err != nil {
		t.Fatal(err)
	}
	var ltOut struct {
		Ticket string `json:"ticket"`
	}
	_ = json.NewDecoder(ltRes.Body).Decode(&ltOut)
	ltRes.Body.Close()
	if ltRes.StatusCode != http.StatusOK || ltOut.Ticket == "" {
		t.Fatalf("expected 200 live ticket, got %d %+v", ltRes.StatusCode, ltOut)
	}
	if s := h.srv.verifyLiveTicket(ltOut.Ticket); s == nil {
		t.Fatalf("verifyLiveTicket rejected valid ticket")
	}

	mtReq, _ := http.NewRequest(http.MethodPost, h.api.URL+"/v1/media/note-123/ticket", nil)
	mtReq.Header.Set("Authorization", "Bearer "+exOut.AccessToken)
	mtReq.Header.Set("Origin", h.srv.cfg.AppOrigin)
	mtReq.Header.Set("X-Estudo", "1")
	mtRes, err := noCookieClient.Do(mtReq)
	if err != nil {
		t.Fatal(err)
	}
	var mtOut struct {
		Ticket    string `json:"ticket"`
		ExpiresAt string `json:"expiresAt"`
	}
	_ = json.NewDecoder(mtRes.Body).Decode(&mtOut)
	mtRes.Body.Close()
	if mtRes.StatusCode != http.StatusOK || mtOut.Ticket == "" {
		t.Fatalf("expected 200 media ticket, got %d %+v", mtRes.StatusCode, mtOut)
	}
	if s := h.srv.verifyMediaTicket(mtOut.Ticket, "note-123"); s == nil {
		t.Fatalf("verifyMediaTicket rejected valid scoped ticket")
	}
	if s := h.srv.verifyMediaTicket(mtOut.Ticket, "other-note"); s != nil {
		t.Fatalf("verifyMediaTicket must reject ticket for a different fileId")
	}

	// 8. Logout revokes device immediately
	outReq, _ := http.NewRequest(http.MethodPost, h.api.URL+"/v1/auth/logout", nil)
	outReq.Header.Set("Authorization", "Bearer "+exOut.DeviceToken)
	outReq.Header.Set("Origin", h.srv.cfg.AppOrigin)
	outReq.Header.Set("X-Estudo", "1")
	outRes, err := noCookieClient.Do(outReq)
	if err != nil {
		t.Fatal(err)
	}
	outRes.Body.Close()
	if outRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on logout, got %d", outRes.StatusCode)
	}
	afterReq, _ := http.NewRequest(http.MethodGet, h.api.URL+"/v1/me", nil)
	afterReq.Header.Set("Authorization", "Bearer "+exOut.DeviceToken)
	afterRes, err := noCookieClient.Do(afterReq)
	if err != nil {
		t.Fatal(err)
	}
	afterRes.Body.Close()
	if afterRes.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", afterRes.StatusCode)
	}
}

func TestDynamicSameSitePolicyCrossHostVsLocal(t *testing.T) {
	srvCross := &Server{cfg: Config{SecureCookies: true, AppOrigin: "https://study.ryns.me", PublicURL: "https://api.study.ryns.me"}}
	if got := srvCross.sessionSameSite(); got != http.SameSiteNoneMode {
		t.Fatalf("expected SameSiteNoneMode for cross-host HTTPS, got %v", got)
	}
	srvLocal := &Server{cfg: Config{SecureCookies: false, AppOrigin: "http://localhost:5173", PublicURL: "http://localhost:8787"}}
	if got := srvLocal.sessionSameSite(); got != http.SameSiteLaxMode {
		t.Fatalf("expected SameSiteLaxMode for local HTTP, got %v", got)
	}
}
