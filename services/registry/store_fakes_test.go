package main

import "context"

// fakeStoreStore drives store-handler branches without a DB.
type fakeStoreStore struct {
	createStoreID  string
	createStoreErr error
	listStores     []storeRow
	listStoresErr  error
	storeByID      storeRow
	storeByIDErr   error
	defaultID      string
	defaultErr     error
	updateStoreErr error
	deleteStoreErr error

	createItemID  string
	createItemErr error
	listItems     []storeItemRow
	listItemsErr  error
	itemByID      storeItemRow
	itemStoreID   string
	itemByIDErr   error
	nativeContent []byte
	nativeItem    storeItemRow
	nativeErr     error
	deleteItemErr error

	createBindingID   string
	createBindingErr  error
	bindingsForStore  []storeBindingRow
	bindingsErr       error
	deleteBindingErr  error
	ctxBindings       []storeBindingRow
	ctxBindingsErr    error
	ctxToStore        []contextRef
	ctxToStoreErr     error
	ctxToItem         []contextRef
	ctxToItemErr      error
	ctxForOwner       []contextRef
	ctxForOwnerErr    error
	skillPackaging    []storeRow
	skillPackagingErr error

	ghToken string
	ghRepo  string
	ghErr   error
	ghPanic bool
	s3creds s3Creds
	s3err   error
}

func (f *fakeStoreStore) CreateStore(context.Context, string, string, string, newStoreInput) (string, error) {
	return f.createStoreID, f.createStoreErr
}
func (f *fakeStoreStore) ListStores(context.Context, string, string) ([]storeRow, error) {
	return f.listStores, f.listStoresErr
}
func (f *fakeStoreStore) StoreByID(context.Context, string, string) (storeRow, error) {
	return f.storeByID, f.storeByIDErr
}
func (f *fakeStoreStore) GetOrCreateDefaultStore(context.Context, string, string, string) (string, error) {
	return f.defaultID, f.defaultErr
}
func (f *fakeStoreStore) UpdateStoreName(context.Context, string, string, string) error {
	return f.updateStoreErr
}
func (f *fakeStoreStore) DeleteStore(context.Context, string, string) error { return f.deleteStoreErr }

func (f *fakeStoreStore) CreateItem(context.Context, string, string, string, string, newItemInput, keyEncryptor) (string, error) {
	return f.createItemID, f.createItemErr
}
func (f *fakeStoreStore) ListItems(_ context.Context, _, _ string, limit, offset int) ([]storeItemRow, error) {
	if f.listItemsErr != nil {
		return nil, f.listItemsErr
	}
	if offset >= len(f.listItems) {
		return nil, nil
	}
	end := offset + limit
	if end > len(f.listItems) || limit <= 0 {
		end = len(f.listItems)
	}
	return f.listItems[offset:end], nil
}
func (f *fakeStoreStore) ItemByID(context.Context, string, string) (storeItemRow, string, error) {
	return f.itemByID, f.itemStoreID, f.itemByIDErr
}
func (f *fakeStoreStore) NativeContent(context.Context, string, string, string, keyEncryptor) ([]byte, storeItemRow, error) {
	return f.nativeContent, f.nativeItem, f.nativeErr
}
func (f *fakeStoreStore) DeleteItem(context.Context, string, string) error { return f.deleteItemErr }

func (f *fakeStoreStore) CreateBinding(context.Context, string, string, string, string, string, string, string) (string, error) {
	return f.createBindingID, f.createBindingErr
}
func (f *fakeStoreStore) ListBindingsForStore(context.Context, string, string) ([]storeBindingRow, error) {
	return f.bindingsForStore, f.bindingsErr
}
func (f *fakeStoreStore) DeleteBinding(context.Context, string, string) error {
	return f.deleteBindingErr
}
func (f *fakeStoreStore) BindingsForContext(context.Context, string, string, string) ([]storeBindingRow, error) {
	return f.ctxBindings, f.ctxBindingsErr
}
func (f *fakeStoreStore) SkillPackagingStores(context.Context, string, string) ([]storeRow, error) {
	return f.skillPackaging, f.skillPackagingErr
}
func (f *fakeStoreStore) ContextsBoundToStore(context.Context, string, string) ([]contextRef, error) {
	return f.ctxToStore, f.ctxToStoreErr
}
func (f *fakeStoreStore) ContextsBoundToItem(context.Context, string, string) ([]contextRef, error) {
	return f.ctxToItem, f.ctxToItemErr
}
func (f *fakeStoreStore) ContextsForOwner(context.Context, string, string) ([]contextRef, error) {
	return f.ctxForOwner, f.ctxForOwnerErr
}
func (f *fakeStoreStore) GithubRepoCreds(context.Context, string, string, string, keyEncryptor) (string, string, error) {
	if f.ghPanic {
		panic("crypto/cipher: incorrect nonce length given to GCM")
	}
	return f.ghToken, f.ghRepo, f.ghErr
}
func (f *fakeStoreStore) S3Creds(context.Context, string, string, string, keyEncryptor) (s3Creds, error) {
	return f.s3creds, f.s3err
}

// fakePartyResolver drives party-guarded handler branches without a DB. parties is
// keyed "kind/id" → the partner ids party to that context; a missing key is an
// absent context (found=false). err short-circuits to a query failure.
type fakePartyResolver struct {
	parties map[string][]string
	err     error
}

func (f fakePartyResolver) Parties(_ context.Context, _, kind, id string) ([]string, bool, error) {
	if f.err != nil {
		return nil, false, f.err
	}
	p, ok := f.parties[kind+"/"+id]
	return p, ok, nil
}

func (f fakePartyResolver) IsParty(ctx context.Context, cid, kind, id, partnerID string) (bool, error) {
	parties, found, err := f.Parties(ctx, cid, kind, id)
	if err != nil || !found {
		return false, err
	}
	for _, p := range parties {
		if p == partnerID {
			return true, nil
		}
	}
	return false, nil
}
