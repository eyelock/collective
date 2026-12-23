package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	cfg := collectiveCfgFrom(r.Context())
	issuer, clientID, publicBaseURL := s.issuer, s.clientID, s.publicBaseURL
	if cfg != nil {
		issuer, clientID, publicBaseURL = cfg.Issuer, cfg.ClientID, cfg.PublicBaseURL
	}

	state := randomID(16)
	verifier := randomID(32)
	s.mu.Lock()
	s.pkce[state] = verifier
	s.mu.Unlock()

	if next := r.URL.Query().Get("next"); signInPath(next) {
		http.SetCookie(w, &http.Cookie{Name: "col_next", Value: next, Path: "/", MaxAge: 600, HttpOnly: true})
	}

	challenge := pkceChallenge(verifier)
	q := url.Values{}
	q.Set("client_id", clientID)
	q.Set("response_type", "code")
	q.Set("redirect_uri", publicBaseURL+"/oauth/callback")
	q.Set("scope", "openid profile email")
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	http.Redirect(w, r, issuer+"/protocol/openid-connect/auth?"+q.Encode(), http.StatusFound)
}

func (s *server) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	cfg := collectiveCfgFrom(r.Context())
	issuer, clientID, publicBaseURL := s.issuer, s.clientID, s.publicBaseURL
	if cfg != nil {
		issuer, clientID, publicBaseURL = cfg.Issuer, cfg.ClientID, cfg.PublicBaseURL
	}

	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")
	if code == "" || state == "" {
		http.Error(w, "missing code or state", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	verifier, ok := s.pkce[state]
	if ok {
		delete(s.pkce, state)
	}
	s.mu.Unlock()
	if !ok {
		http.Error(w, "unknown state", http.StatusBadRequest)
		return
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", clientID)
	form.Set("code", code)
	form.Set("redirect_uri", publicBaseURL+"/oauth/callback")
	form.Set("code_verifier", verifier)
	req, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, issuer+"/protocol/openid-connect/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		http.Error(w, "token exchange failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		s.logger.Error("token exchange rejected", "status", resp.StatusCode, "body", string(body))
		http.Error(w, "token exchange rejected: "+string(body), http.StatusBadGateway)
		return
	}
	var tok struct {
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		ExpiresIn        int    `json:"expires_in"`
		RefreshExpiresIn int    `json:"refresh_expires_in"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		http.Error(w, "malformed token response", http.StatusBadGateway)
		return
	}
	claims, errMsg := s.authn.VerifyToken(r.Context(), tok.AccessToken)
	if errMsg != "" {
		s.logger.Error("access token verification failed", "reason", errMsg)
		http.Error(w, "token verification failed: "+errMsg, http.StatusBadGateway)
		return
	}
	// Reject tokens whose collective_id doesn't match the host's collective
	// (ADR-0104 session isolation — a c1 login cannot create a c0 session).
	if cfg != nil && claims.CollectiveID != cfg.Slug {
		s.logger.Error("callback realm mismatch", "token_collective", claims.CollectiveID, "host_collective", cfg.Slug)
		http.Error(w, "realm mismatch", http.StatusForbidden)
		return
	}
	accessExpiry := tokenExpiry(tok.AccessToken)
	if accessExpiry.IsZero() && tok.ExpiresIn > 0 {
		accessExpiry = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	}
	sessionExpiry := time.Time{}
	if tok.RefreshExpiresIn > 0 {
		sessionExpiry = time.Now().Add(time.Duration(tok.RefreshExpiresIn) * time.Second)
	}
	cookieMaxAge := tok.RefreshExpiresIn
	if cookieMaxAge == 0 {
		cookieMaxAge = int(sessionTTL.Seconds())
	}
	id := s.newSession(tok.AccessToken, tok.RefreshToken, claims.PartnerID, claims.Username, claims.CollectiveID, accessExpiry, sessionExpiry)
	if sess := s.getSession(id); sess != nil {
		sess.IsCollectiveAdmin = s.isCollectiveAdmin(r.Context(), sess)
		// Tier-aware home (ADR-0120): an Associate has an introducer edge, a
		// Partner does not. Everyone now logs in via real OIDC, so this probe —
		// not a member-session flag — drives the Associate face + /associate home.
		sess.IsMember = s.isAssociate(r.Context(), sess)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   cookieMaxAge,
	})

	next := "/"
	if c, err := r.Cookie("col_next"); err == nil && c.Value != "" {
		// Checked here as well as in handleLogin: a cookie can be set elsewhere.
		if signInPath(c.Value) {
			next = c.Value
		}
		http.SetCookie(w, &http.Cookie{Name: "col_next", MaxAge: -1, Path: "/"})
	}
	http.Redirect(w, r, next, http.StatusFound)
}

func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	cfg := collectiveCfgFrom(r.Context())
	issuer, clientID, publicBaseURL := s.issuer, s.clientID, s.publicBaseURL
	if cfg != nil {
		issuer, clientID, publicBaseURL = cfg.Issuer, cfg.ClientID, cfg.PublicBaseURL
	}

	if c, err := r.Cookie(sessionCookieName); err == nil {
		s.dropSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookieName, MaxAge: -1, Path: "/"})
	q := url.Values{}
	q.Set("post_logout_redirect_uri", publicBaseURL+"/login")
	q.Set("client_id", clientID)
	http.Redirect(w, r, issuer+"/protocol/openid-connect/logout?"+q.Encode(), http.StatusFound)
}

// tryRefreshToken exchanges sess.RefreshToken for a fresh access token against
// the per-collective Keycloak issuer (ADR-0104 host routing — never the global
// env). On success sess is updated in place and the session cookie is rewritten
// to reflect the new refresh token's lifetime. On failure the session is dropped
// and a /login redirect is written; callers must return immediately when false.
func (s *server) tryRefreshToken(w http.ResponseWriter, r *http.Request, sessID string, sess *session) bool {
	cfg := collectiveCfgFrom(r.Context())
	issuer, clientID := s.issuer, s.clientID
	if cfg != nil {
		issuer, clientID = cfg.Issuer, cfg.ClientID
	}

	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", clientID)
	form.Set("refresh_token", sess.RefreshToken)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		issuer+"/protocol/openid-connect/token", strings.NewReader(form.Encode()))
	if err != nil {
		s.logger.Error("refresh token request build failed", "err", err)
		s.failToLogin(w, r, sessID)
		return false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.logger.Error("refresh token request failed", "err", err)
		s.failToLogin(w, r, sessID)
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		s.logger.Error("refresh token rejected", "status", resp.StatusCode)
		s.failToLogin(w, r, sessID)
		return false
	}

	var tok struct {
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		ExpiresIn        int    `json:"expires_in"`
		RefreshExpiresIn int    `json:"refresh_expires_in"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		s.logger.Error("refresh token response malformed")
		s.failToLogin(w, r, sessID)
		return false
	}

	accessExpiry := tokenExpiry(tok.AccessToken)
	if accessExpiry.IsZero() && tok.ExpiresIn > 0 {
		accessExpiry = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	}

	s.mu.Lock()
	sess.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		sess.RefreshToken = tok.RefreshToken
	}
	sess.TokenExpiry = accessExpiry
	newMaxAge := 0
	if tok.RefreshExpiresIn > 0 {
		sess.Expires = time.Now().Add(time.Duration(tok.RefreshExpiresIn) * time.Second)
		newMaxAge = tok.RefreshExpiresIn
	}
	s.mu.Unlock()

	if newMaxAge > 0 {
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    sessID,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   newMaxAge,
		})
	}
	return true
}

// failToLogin drops the session, clears the cookie, and redirects to /login.
// Used by tryRefreshToken on any failure so the user re-authenticates cleanly.
func (s *server) failToLogin(w http.ResponseWriter, r *http.Request, sessID string) {
	s.dropSession(sessID)
	http.SetCookie(w, &http.Cookie{Name: sessionCookieName, MaxAge: -1, Path: "/"})
	redirectToLogin(w, r)
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
