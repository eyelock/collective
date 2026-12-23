package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eyelock/collective/libs/outbound"
)

func TestS3Store_NeverReachesAnInternalAddress(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	b := newS3Backend(s3Creds{EndpointURL: srv.URL, AccessKey: "a", SecretKey: "s", Bucket: "b"}, nil)
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"list": func() error { _, err := b.List(ctx, StoreRef{}); return err },
		"get":  func() error { _, _, err := b.Get(ctx, StoreRef{}, "k"); return err },
		"put": func() error {
			_, err := b.Put(ctx, StoreRef{}, "k", strings.NewReader("x"), BackendItem{})
			return err
		},
		"delete": func() error { return b.Delete(ctx, StoreRef{}, "k") },
	} {
		if err := call(); !errors.Is(err, outbound.ErrRefused) {
			t.Errorf("%s: err = %v, want ErrRefused", name, err)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the internal server got %d requests", n)
	}
}
