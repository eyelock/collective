package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyelock/collective/adapters/channels"
	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/outbound"
)

func TestPartnerRuntime_NeverReachesAnInternalAddress(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	signer, err := auth.GenerateSigner("iss")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = newPartnerRuntimeClient(signer, 5*time.Second).Invoke(context.Background(), srv.URL, invokeRequest{}, 0)
	if !errors.Is(err, outbound.ErrRefused) {
		t.Errorf("err = %v, want ErrRefused", err)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the internal server got %d requests", n)
	}
}

func TestNotificationDelivery_NeverReachesAnInternalAddress(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "")
	for name, creds := range map[string]func(addr, port string) (string, map[string]string){
		"slack": func(addr, _ string) (string, map[string]string) {
			return "slack", map[string]string{"bot_token": "t", "api_base": "http://" + addr}
		},
		"email starttls": func(_, port string) (string, map[string]string) {
			return "email", map[string]string{"smtp_host": "127.0.0.1", "smtp_port": port, "smtp_security": "starttls"}
		},
		"email tls": func(_, port string) (string, map[string]string) {
			return "email", map[string]string{"smtp_host": "127.0.0.1", "smtp_port": port, "smtp_security": "tls"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			var hits atomic.Int32
			done := make(chan struct{})
			go func() {
				defer close(done)
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					hits.Add(1)
					_ = c.Close()
				}
			}()
			_, port, _ := net.SplitHostPort(ln.Addr().String())
			adapter, m := creds(ln.Addr().String(), port)
			_, err = newDeliveryRegistry().Dispatch(context.Background(), adapter, m, channels.DeliveryRequest{Address: "a@example.com"})
			_ = ln.Close()
			<-done
			if !errors.Is(err, outbound.ErrRefused) {
				t.Errorf("err = %v, want ErrRefused", err)
			}
			if n := hits.Load(); n != 0 {
				t.Errorf("the internal server got %d connections", n)
			}
		})
	}
}
