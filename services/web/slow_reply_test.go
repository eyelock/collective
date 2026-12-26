package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/eyelock/collective/libs/svcclient"
)

// A page action can wait on a model for longer than the server's WriteTimeout,
// and the browser must still get the reply.
func TestSlowGatewayReplyReachesBrowser(t *testing.T) {
	const writeTimeout, gatewayDelay = 100 * time.Millisecond, 500 * time.Millisecond

	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(gatewayDelay)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer gateway.Close()

	s := newTestServer(t, nil, nil, nil)
	s.gateway = svcclient.New(gateway.URL)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /discussions/{id}/messages", func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), sessionCtxKey{}, &session{})
		s.handlePostDiscussionMessage(w, r.WithContext(ctx))
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: withLogging(s.logger, s.handler(mux)), WriteTimeout: writeTimeout}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.PostForm("http://"+ln.Addr().String()+"/discussions/d1/messages", url.Values{"text": {"@slow-poke hello"}})
	if err != nil {
		t.Fatalf("the browser got no reply: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", resp.StatusCode)
	}
}
