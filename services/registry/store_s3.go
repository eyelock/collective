// s3 store backend (ADR-0079 + ADR-0070).
//
// An s3 store references a partner's OWN S3-compatible bucket (MinIO, Hetzner
// object storage, Backblaze B2, AWS S3 — anything that speaks the S3 API). Unlike
// github-repo, this backend is FULL read-write at rung 1 (CanWrite=true): the
// platform lists/streams the bucket's objects AND brokers uploads/deletes through
// to it. Bytes always live in the partner's bucket — Collective never warehouses
// them (ADR-0003): an s3 file item carries NO content_encrypted; backend_key is the
// object key (prefix + filename).
//
// Credentials come from the owner's partner_integrations row (ADR-0070), stored as
// the JSON map the gateway writes ({endpoint_url, access_key, secret_key, bucket,
// optional prefix}), decrypted by the store layer and handed in as s3Creds.
//
// Client posture: hand-rolled minimal AWS SigV4 over net/http, matching this repo's
// slim-module discipline (the registry module has two direct deps; the github-repo
// backend is the precedent — a small net/http client, not a vendor SDK). We need
// only four single-request operations (list / get / put / delete object), each a
// signed GET/PUT/DELETE, so a focused signer is far lighter than aws-sdk-go-v2 or
// minio-go and pulls in nothing new.
package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/eyelock/collective/libs/outbound"
)

// s3Creds is the decrypted credential set for an s3 store (the gateway's JSON map).
type s3Creds struct {
	EndpointURL string // e.g. https://s3.eu-central-1.amazonaws.com or http://minio:9000
	AccessKey   string
	SecretKey   string
	Bucket      string
	Prefix      string // optional key prefix; "" = bucket root
	Region      string // optional; defaults to us-east-1 (works for MinIO + path-style)
}

// s3Backend lists/streams/writes/deletes a partner's bucket over the S3 API.
type s3Backend struct {
	creds  s3Creds
	client *http.Client
}

func newS3Backend(creds s3Creds, hc *http.Client) s3Backend {
	if hc == nil {
		// endpoint_url is supplied by a member.
		hc = outbound.Client(0)
	}
	if creds.Region == "" {
		creds.Region = "us-east-1"
	}
	return s3Backend{creds: creds, client: hc}
}

func (s3Backend) Type() string { return "s3" }

// Caps: full read-write — the first external backend that brokers writes.
func (s3Backend) Caps() BackendCaps {
	return BackendCaps{CanList: true, CanGet: true, CanWrite: true}
}

// objectKey prefixes a key with the store's configured prefix (if any). The prefix
// is treated as a folder: "<prefix>/<key>" with a single separating slash.
func (b s3Backend) objectKey(key string) string {
	p := strings.Trim(b.creds.Prefix, "/")
	k := strings.TrimPrefix(key, "/")
	if p == "" {
		return k
	}
	return p + "/" + k
}

// List returns the file items under the store's prefix (ListObjectsV2). Directory
// "common prefixes" are not items — only object keys are.
func (b s3Backend) List(ctx context.Context, _ StoreRef) ([]BackendItem, error) {
	q := url.Values{}
	q.Set("list-type", "2")
	if p := strings.Trim(b.creds.Prefix, "/"); p != "" {
		q.Set("prefix", p+"/")
	}
	body, err := b.do(ctx, http.MethodGet, "", q, nil, "")
	if err != nil {
		return nil, err
	}
	var lr listBucketResult
	if err := xml.Unmarshal(body, &lr); err != nil {
		return nil, fmt.Errorf("s3: list: parse: %w", err)
	}
	prefix := strings.Trim(b.creds.Prefix, "/")
	out := make([]BackendItem, 0, len(lr.Contents))
	for _, o := range lr.Contents {
		// Skip the prefix "folder" marker itself and any nested-folder placeholders.
		if strings.HasSuffix(o.Key, "/") {
			continue
		}
		name := o.Key
		if prefix != "" {
			name = strings.TrimPrefix(name, prefix+"/")
		}
		out = append(out, BackendItem{Key: name, Title: name, SizeBytes: o.Size})
	}
	return out, nil
}

// Get streams one object's content. The caller closes the reader.
func (b s3Backend) Get(ctx context.Context, _ StoreRef, key string) (io.ReadCloser, BackendItem, error) {
	resp, err := b.doRaw(ctx, http.MethodGet, b.objectKey(key), nil, nil, emptyPayloadHash)
	if err != nil {
		return nil, BackendItem{}, err
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return nil, BackendItem{}, fmt.Errorf("s3: get %s -> %d: %s", key, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	meta := BackendItem{Key: key, Title: key, ContentType: resp.Header.Get("Content-Type"), SizeBytes: resp.ContentLength}
	return resp.Body, meta, nil
}

// Put writes content into the bucket. The whole body is read into memory first so
// the request can be SigV4-signed with a precise payload hash (the per-item cap
// keeps this bounded — ADR-0079's 25MB ceiling is enforced at the handler).
func (b s3Backend) Put(ctx context.Context, _ StoreRef, key string, r io.Reader, meta BackendItem) (BackendItem, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return BackendItem{}, err
	}
	ct := meta.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	resp, err := b.doRaw(ctx, http.MethodPut, b.objectKey(key), nil, data, hashHex(data), header{"Content-Type", ct})
	if err != nil {
		return BackendItem{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return BackendItem{}, fmt.Errorf("s3: put %s -> %d: %s", key, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return BackendItem{Key: key, Title: key, ContentType: ct, SizeBytes: int64(len(data))}, nil
}

// Delete removes an object from the bucket.
func (b s3Backend) Delete(ctx context.Context, _ StoreRef, key string) error {
	resp, err := b.doRaw(ctx, http.MethodDelete, b.objectKey(key), nil, nil, emptyPayloadHash)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	// S3 returns 204 on delete (and 204 even if the key was already absent).
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("s3: delete %s -> %d: %s", key, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// --- request building + SigV4 -----------------------------------------------

type header struct{ k, v string }

const emptyPayloadHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" // sha256("")

// listBucketResult is the subset of ListObjectsV2 XML we read.
type listBucketResult struct {
	XMLName  xml.Name      `xml:"ListBucketResult"`
	Contents []listContent `xml:"Contents"`
}

type listContent struct {
	Key  string `xml:"Key"`
	Size int64  `xml:"Size"`
}

// do issues a signed request whose response body is fully read and returned (used
// for list, where the body is small XML). Non-2xx surfaces as an error.
func (b s3Backend) do(ctx context.Context, method, objectKey string, query url.Values, body []byte, payloadHash string, hdrs ...header) ([]byte, error) {
	if payloadHash == "" {
		payloadHash = emptyPayloadHash
	}
	resp, err := b.doRaw(ctx, method, objectKey, query, body, payloadHash, hdrs...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("s3: %s %s -> %d: %s", method, objectKey, resp.StatusCode, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// doRaw builds, signs, and sends one request, returning the live response (caller
// owns Body). Path-style addressing (endpoint/bucket/key) is used so the one client
// works against MinIO, Hetzner, Backblaze, and AWS alike without DNS gymnastics.
func (b s3Backend) doRaw(ctx context.Context, method, objectKey string, query url.Values, body []byte, payloadHash string, hdrs ...header) (*http.Response, error) {
	if payloadHash == "" {
		payloadHash = emptyPayloadHash
	}
	endpoint := strings.TrimRight(b.creds.EndpointURL, "/")
	if endpoint == "" {
		return nil, fmt.Errorf("s3: endpoint_url is required")
	}
	eu, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("s3: bad endpoint_url: %w", err)
	}
	// Canonical path: /<bucket>/<key>, each segment escaped per S3 rules.
	canonPath := "/" + b.creds.Bucket
	if objectKey != "" {
		canonPath += "/" + s3EscapePath(objectKey)
	}
	u := *eu
	u.Path = canonPath
	if query != nil {
		u.RawQuery = canonicalQuery(query)
	}

	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytesReader(body))
	if err != nil {
		return nil, err
	}
	for _, h := range hdrs {
		req.Header.Set(h.k, h.v)
	}
	b.sign(req, eu.Host, canonPath, query, payloadHash)
	return b.client.Do(req)
}

// sign applies AWS Signature Version 4 to req (header-based, single-chunk payload).
func (b s3Backend) sign(req *http.Request, host, canonPath string, query url.Values, payloadHash string) {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req.Header.Set("Host", host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	// Signed headers: host, x-amz-content-sha256, x-amz-date, plus content-type when set.
	signed := []string{"host", "x-amz-content-sha256", "x-amz-date"}
	canonHeaders := "host:" + host + "\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:" + amzDate + "\n"
	if ct := req.Header.Get("Content-Type"); ct != "" {
		signed = append(signed, "content-type")
		canonHeaders = "content-type:" + ct + "\n" + canonHeaders
	}
	sort.Strings(signed)
	signedHeaders := strings.Join(signed, ";")

	canonQuery := ""
	if query != nil {
		canonQuery = canonicalQuery(query)
	}
	canonicalRequest := req.Method + "\n" +
		canonPath + "\n" +
		canonQuery + "\n" +
		canonHeaders + "\n" +
		signedHeaders + "\n" +
		payloadHash

	scope := dateStamp + "/" + b.creds.Region + "/s3/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" +
		amzDate + "\n" +
		scope + "\n" +
		hashHex([]byte(canonicalRequest))

	kDate := hmacSHA256([]byte("AWS4"+b.creds.SecretKey), dateStamp)
	kRegion := hmacSHA256(kDate, b.creds.Region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	auth := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		b.creds.AccessKey, scope, signedHeaders, signature)
	req.Header.Set("Authorization", auth)
}

func bytesReader(b []byte) io.Reader {
	if b == nil {
		return nil
	}
	return bytes.NewReader(b)
}

func hashHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

// canonicalQuery renders query params sorted by key, with both keys and values
// URI-encoded per SigV4 (RFC 3986), which Go's url.Values.Encode already matches
// closely enough for the single "list-type=2&prefix=..." case S3 list uses.
func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vals := q[k]
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, s3EscapeQuery(k)+"="+s3EscapeQuery(v))
		}
	}
	return strings.Join(parts, "&")
}

// s3EscapePath encodes an object key for the canonical URI: every segment is
// percent-encoded but the "/" separators are preserved (S3 treats keys as flat,
// but slashes in a key are kept literal in the path).
func s3EscapePath(key string) string {
	segs := strings.Split(key, "/")
	for i, s := range segs {
		segs[i] = s3EscapeQuery(s)
	}
	return strings.Join(segs, "/")
}

// s3EscapeQuery is RFC-3986 unreserved-set percent-encoding (A-Z a-z 0-9 - _ . ~),
// which is what SigV4 requires (Go's url.QueryEscape uses '+' for space and leaves
// other chars unescaped, so we encode by hand).
func s3EscapeQuery(s string) string {
	const unreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.~"
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if strings.IndexByte(unreserved, c) >= 0 {
			sb.WriteByte(c)
		} else {
			fmt.Fprintf(&sb, "%%%02X", c)
		}
	}
	return sb.String()
}
