package main

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"

	emailadapter "github.com/eyelock/collective/adapters/email"
	"github.com/eyelock/collective/libs/outbound"
)

func TestInboundIMAP_NeverReachesAnInternalAddress(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "")
	for _, security := range []string{"none", "starttls", "tls"} {
		t.Run(security, func(t *testing.T) {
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
			cfg := senderConfig(map[string]string{
				"inbound_mode": "imap_poll", "imap_host": "127.0.0.1", "imap_port": port, "smtp_security": security,
			})
			_, err = emailadapter.PollIMAP(context.Background(), cfg)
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
