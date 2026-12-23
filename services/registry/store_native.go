// Native store backend (ADR-0079).
//
// Native is the zero-setup default. A native store's file bytes do NOT live in an
// external system — they live in store_items.content_encrypted as workspace-
// encrypted BYTEA, reusing the ADR-0062 substrate (libs/skills + workspace_keys),
// the same bytes-at-rest model as skill bodies. Because the content lives in the
// registry's own DB, the native content path is handled inline by the store layer
// (encrypt-on-put, decrypt-on-get against the workspace key); the StoreBackend
// methods here exist to satisfy the seam and to declare native's capability set.
// They return errNativeInline so an accidental dispatch is caught loudly rather
// than silently no-op'ing.
package main

import (
	"context"
	"errors"
	"io"
)

// errNativeInline marks that a native backend op was dispatched through the
// generic StoreBackend path instead of the inline DB-encrypted path. It is a
// programmer error, never surfaced to a client.
var errNativeInline = errors.New("store: native content is handled inline by the store layer")

type nativeBackend struct{}

func (nativeBackend) Type() string { return "native" }

func (nativeBackend) Caps() BackendCaps {
	return BackendCaps{CanList: true, CanGet: true, CanWrite: true}
}

func (nativeBackend) List(context.Context, StoreRef) ([]BackendItem, error) {
	return nil, errNativeInline
}

func (nativeBackend) Get(context.Context, StoreRef, string) (io.ReadCloser, BackendItem, error) {
	return nil, BackendItem{}, errNativeInline
}

func (nativeBackend) Put(context.Context, StoreRef, string, io.Reader, BackendItem) (BackendItem, error) {
	return BackendItem{}, errNativeInline
}

func (nativeBackend) Delete(context.Context, StoreRef, string) error {
	return errNativeInline
}
