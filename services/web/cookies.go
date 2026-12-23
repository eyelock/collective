package main

import (
	"net/http"
	"strings"
)

// setCookie writes one of the web's cookies. A clear must carry the same
// attributes as the cookie it removes, so both go through here. No page script
// reads any of them.
func (s *server) setCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.secureCookies(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *server) clearCookie(w http.ResponseWriter, r *http.Request, name string) {
	s.setCookie(w, r, name, "", -1)
}

// secureCookies is false only when the site is served over plain http, as in
// local development: the public base URL (WEB_PUBLIC_URL) says so, as it does
// for redirect URIs. A proxy reporting https turns it on whatever the setting.
func (s *server) secureCookies(r *http.Request) bool {
	return !strings.HasPrefix(s.publicBaseFor(r), "http://") || r.Header.Get("X-Forwarded-Proto") == "https"
}
