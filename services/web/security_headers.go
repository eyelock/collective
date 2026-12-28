package main

import (
	"net/http"
	"strings"
)

// contentSecurityPolicy keeps scripts, styles, frames and requests to the
// service's own origin. The templates still use inline scripts, handlers and
// styles, hence 'unsafe-inline'. Images may come from any https host because
// member-written markdown can embed them, and from data: URLs, which the
// preview of an image attached in the concierge uses.
var contentSecurityPolicy = securityPolicy("")

// helpSecurityPolicy also admits the CDN the Help site loads docsify from.
var helpSecurityPolicy = securityPolicy(" https://cdn.jsdelivr.net")

func securityPolicy(assets string) string {
	return "default-src 'self'; " +
		"script-src 'self' 'unsafe-inline'" + assets + "; " +
		"style-src 'self' 'unsafe-inline'" + assets + "; " +
		"img-src 'self' data: blob: https:; " +
		"font-src 'self' data:" + assets + "; " +
		"connect-src 'self'" + assets + "; " +
		"object-src 'none'; " +
		"base-uri 'self'; " +
		"frame-ancestors 'none'"
}

// handler is the service as it is served: every route, with the headers every
// response carries.
func (s *server) handler(mux *http.ServeMux) http.Handler {
	return withReplyController(withSecurityHeaders(s.resolveCollective(mux)))
}

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		policy := contentSecurityPolicy
		if strings.HasPrefix(r.URL.Path, "/help/") {
			policy = helpSecurityPolicy
		}
		w.Header().Set("Content-Security-Policy", policy)
		next.ServeHTTP(w, r)
	})
}
