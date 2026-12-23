package main

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
)

// TestS3Backend_LiveMinIO exercises the real s3Backend against a live MinIO. It is
// SKIPPED unless S3_LIVE_ENDPOINT is set, so it never runs in CI — it is the local
// "live before done" proof that the hand-rolled SigV4 actually authenticates with a
// real S3-compatible server (httptest fakes can't catch a signing bug).
//
//	S3_LIVE_ENDPOINT=http://localhost:9000 S3_LIVE_BUCKET=collective-store \
//	  go test ./services/registry -run TestS3Backend_LiveMinIO -v
func TestS3Backend_LiveMinIO(t *testing.T) {
	endpoint := os.Getenv("S3_LIVE_ENDPOINT")
	if endpoint == "" {
		t.Skip("set S3_LIVE_ENDPOINT to run the live MinIO proof")
	}
	bucket := os.Getenv("S3_LIVE_BUCKET")
	if bucket == "" {
		bucket = "collective-store"
	}
	b := newS3Backend(s3Creds{
		EndpointURL: endpoint,
		AccessKey:   envOr("S3_LIVE_ACCESS_KEY", "minioadmin"),
		SecretKey:   envOr("S3_LIVE_SECRET_KEY", "minioadmin"),
		Bucket:      bucket,
		Prefix:      "live-test",
	}, nil)
	ctx := context.Background()

	// PUT
	if _, err := b.Put(ctx, StoreRef{}, "hello.txt", strings.NewReader("live minio bytes"), BackendItem{ContentType: "text/plain"}); err != nil {
		t.Fatalf("live put: %v", err)
	}
	// LIST
	items, err := b.List(ctx, StoreRef{})
	if err != nil {
		t.Fatalf("live list: %v", err)
	}
	found := false
	for _, it := range items {
		if it.Key == "hello.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("live list did not surface hello.txt: %+v", items)
	}
	// GET
	rc, _, err := b.Get(ctx, StoreRef{}, "hello.txt")
	if err != nil {
		t.Fatalf("live get: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "live minio bytes" {
		t.Fatalf("live round-trip = %q", got)
	}
	// DELETE
	if err := b.Delete(ctx, StoreRef{}, "hello.txt"); err != nil {
		t.Fatalf("live delete: %v", err)
	}
	t.Logf("live MinIO walk OK: put → list → get → delete against %s/%s", endpoint, bucket)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
