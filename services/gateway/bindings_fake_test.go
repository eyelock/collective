// bindings_fake_test.go — a package-main-side fake implementing bindings.Store
// (bindingStore), for spine_writers_wrapper_test.go (the `spine_writers`
// domain, already moved) which constructs a raw &server{...} wiring
// srv.bindings directly to exercise the channel-ingest anchor path
// (ADR-0114). internal/bindings' own tests carry their own, fuller copy
// (store_test.go) — this is a deliberate duplication of test doubles across
// the package boundary, the same shape as forums_fake_test.go/
// partner_integration_fake_test.go (ADR-0179 Tier 2 slice 9).
package main

import "context"

type fakeBindingStore struct {
	discCreateID           string
	discCreateErr          error
	createdDiscScopeType   string
	createdDiscAdapterType string
	createdDiscExternalRef string
	createdDiscIsPrimary   bool
}

var _ bindingStore = (*fakeBindingStore)(nil)

func (f *fakeBindingStore) ListDiscussionBindings(_ context.Context, _, _, _ string) ([]DiscussionBinding, error) {
	return nil, nil
}
func (f *fakeBindingStore) ListBindingsForDiscussion(_ context.Context, _, _ string) ([]DiscussionBinding, error) {
	return nil, nil
}
func (f *fakeBindingStore) CreateDiscussionBinding(_ context.Context, _, scopeType, _, adapterType, externalRef string, isPrimary bool, _, _ *string, _ bool) (string, error) {
	f.createdDiscScopeType = scopeType
	f.createdDiscAdapterType = adapterType
	f.createdDiscExternalRef = externalRef
	f.createdDiscIsPrimary = isPrimary
	return f.discCreateID, f.discCreateErr
}
func (f *fakeBindingStore) DiscussionBindingScope(_ context.Context, _, _ string) (string, string, bool, error) {
	return "", "", false, nil
}
func (f *fakeBindingStore) DeleteDiscussionBinding(_ context.Context, _, _ string) error {
	return nil
}
func (f *fakeBindingStore) ListTaskBindings(_ context.Context, _, _ string) ([]TaskBinding, error) {
	return nil, nil
}
func (f *fakeBindingStore) CreateTaskBinding(_ context.Context, _, _, _, _ string, _ bool, _, _ *string, _ bool) (string, error) {
	return "", nil
}
func (f *fakeBindingStore) DeleteTaskBinding(_ context.Context, _, _ string) error { return nil }
func (f *fakeBindingStore) UpdateTaskBindingExternalRef(_ context.Context, _, _, _ string) error {
	return nil
}
func (f *fakeBindingStore) TaskBindingTicket(_ context.Context, _, _ string) (string, bool, error) {
	return "", false, nil
}
