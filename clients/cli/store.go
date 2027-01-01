// Store spine CLI verbs (ADR-0079 slice 2 — the parity the slice-1 ADR deferred).
//
//	collective store list   [-workspace <slug>]
//	collective store create -name <n> [-backend native|github-repo|s3] [-repo o/r] [-integration <id>] [-bucket <b>] [-prefix <p>] [-workspace <slug>]
//	collective store rename -store <id> -name <n>
//	collective store delete -store <id>
//	collective store items  -store <id>
//	collective store upload -store <id> -file <path> [-title <t>]
//	collective store link   -store <id> -url <u> [-title <t>]
//	collective store item-delete -item <id>
//	collective store bind   -store <id> -context-kind collaboration|project -context-id <id> [-item <id>]
//	collective store bind   -store <id> -agent <name>   # available to the agent at runtime
//	collective store bind   -store <id> -skill <name>   # packaged with the skill (ships in its YNH bundle)
//	collective store unbind -binding <id>
//	collective store bindings -store <id>
//
// Identity rides the cached JWT; the registry derives caller + collective from it.
package main

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"flag"
)

func cmdStore(args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: collective store <list|create|rename|delete|items|upload|link|item-delete|bind|unbind|bindings>")
		return fmt.Errorf("subcommand required")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		return cmdStoreList(rest)
	case "create":
		return cmdStoreCreate(rest)
	case "rename":
		return cmdStoreRename(rest)
	case "delete":
		return cmdStoreDelete(rest)
	case "items":
		return cmdStoreItems(rest)
	case "upload":
		return cmdStoreUpload(rest)
	case "link":
		return cmdStoreLink(rest)
	case "item-delete":
		return cmdStoreItemDelete(rest)
	case "bind":
		return cmdStoreBind(rest)
	case "unbind":
		return cmdStoreUnbind(rest)
	case "bindings":
		return cmdStoreBindings(rest)
	default:
		return fmt.Errorf("unknown store subcommand: %s", sub)
	}
}

func cmdStoreList(args []string) error {
	fs := flag.NewFlagSet("store list", flag.ContinueOnError)
	slug := fs.String("workspace", "", "workspace slug (defaults to caller's own)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	ws, err := resolveWorkspaceSlug(slug)
	if err != nil {
		return err
	}
	body, status, err := regCall(http.MethodGet, "/v1/workspaces/"+url.PathEscape(ws)+"/stores", nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdStoreCreate(args []string) error {
	fs := flag.NewFlagSet("store create", flag.ContinueOnError)
	name := fs.String("name", "", "store name (required)")
	backend := fs.String("backend", "native", "native | github-repo | s3")
	repo := fs.String("repo", "", "owner/name (github-repo only)")
	integration := fs.String("integration", "", "partner_integration_id (github-repo / s3)")
	bucket := fs.String("bucket", "", "bucket name (s3 only)")
	prefix := fs.String("prefix", "", "optional key prefix inside the bucket (s3 only)")
	slug := fs.String("workspace", "", "workspace slug (defaults to caller's own)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *name == "" {
		return fmt.Errorf("-name is required")
	}
	// Refuse a flag the chosen backend would drop.
	usedBy := map[string][]string{
		"repo":        {"github-repo"},
		"integration": {"github-repo", "s3"},
		"bucket":      {"s3"},
		"prefix":      {"s3"},
	}
	for _, f := range []string{"repo", "integration", "bucket", "prefix"} {
		if flagWasSet(fs, f) && !slices.Contains(usedBy[f], *backend) {
			return fmt.Errorf("-%s does not apply to a %s store", f, *backend)
		}
	}
	if *prefix != "" && *bucket == "" {
		return fmt.Errorf("-prefix needs -bucket")
	}
	ws, err := resolveWorkspaceSlug(slug)
	if err != nil {
		return err
	}
	req := map[string]string{"name": *name, "backend": *backend}
	switch *backend {
	case "github-repo":
		if *repo == "" || *integration == "" {
			return fmt.Errorf("-repo and -integration are required for a github-repo store")
		}
		req["repo"] = *repo
		req["partner_integration_id"] = *integration
	case "s3":
		if *integration == "" {
			return fmt.Errorf("-integration is required for an s3 store (the bucket credentials)")
		}
		req["partner_integration_id"] = *integration
		// The bucket + optional prefix become the store's "bucket[/prefix]" container.
		if c := s3Container(*bucket, *prefix); c != "" {
			req["repo"] = c
		}
	}
	body, status, err := regCall(http.MethodPost, "/v1/workspaces/"+url.PathEscape(ws)+"/stores", req, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

// s3Container joins a bucket + optional prefix into the "bucket[/prefix]" form the
// registry stores in a store's repo field (the per-store container override).
func s3Container(bucket, prefix string) string {
	bucket = strings.Trim(strings.TrimSpace(bucket), "/")
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if bucket == "" {
		return ""
	}
	if prefix == "" {
		return bucket
	}
	return bucket + "/" + prefix
}

func cmdStoreRename(args []string) error {
	fs := flag.NewFlagSet("store rename", flag.ContinueOnError)
	store := fs.String("store", "", "store id (required)")
	name := fs.String("name", "", "new name (required)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *store == "" || *name == "" {
		return fmt.Errorf("-store and -name are required")
	}
	body, status, err := regCall(http.MethodPatch, "/v1/stores/"+url.PathEscape(*store), map[string]string{"name": *name}, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdStoreDelete(args []string) error {
	fs := flag.NewFlagSet("store delete", flag.ContinueOnError)
	store := fs.String("store", "", "store id (required)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *store == "" {
		return fmt.Errorf("-store is required")
	}
	body, status, err := regCall(http.MethodDelete, "/v1/stores/"+url.PathEscape(*store), nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdStoreItems(args []string) error {
	fs := flag.NewFlagSet("store items", flag.ContinueOnError)
	store := fs.String("store", "", "store id (required)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *store == "" {
		return fmt.Errorf("-store is required")
	}
	body, status, err := regCall(http.MethodGet, "/v1/stores/"+url.PathEscape(*store)+"/items", nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdStoreUpload(args []string) error {
	fs := flag.NewFlagSet("store upload", flag.ContinueOnError)
	store := fs.String("store", "", "store id (required)")
	file := fs.String("file", "", "path to the file to upload (required)")
	title := fs.String("title", "", "item title (defaults to the filename)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *store == "" {
		return fmt.Errorf("-store is required")
	}
	if *file == "" {
		return fmt.Errorf("-file is required")
	}
	f, err := os.Open(*file) //nolint:gosec // user-supplied path is the point of the verb
	if err != nil {
		return fmt.Errorf("open file: %w", err)
	}
	defer func() { _ = f.Close() }()

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if *title != "" {
		_ = mw.WriteField("title", *title)
	}
	part, err := mw.CreateFormFile("file", filepath.Base(*file))
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, f); err != nil {
		return err
	}
	_ = mw.Close()

	tok, err := loadToken()
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, registryURL()+"/v1/stores/"+url.PathEscape(*store)+"/items", &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return doAndPrint(req)
}

func cmdStoreLink(args []string) error {
	fs := flag.NewFlagSet("store link", flag.ContinueOnError)
	store := fs.String("store", "", "store id (required)")
	u := fs.String("url", "", "link URL (required)")
	title := fs.String("title", "", "item title (defaults to the URL)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *store == "" || *u == "" {
		return fmt.Errorf("-store and -url are required")
	}
	body, status, err := regCall(http.MethodPost, "/v1/stores/"+url.PathEscape(*store)+"/items",
		map[string]string{"title": *title, "url": *u}, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdStoreItemDelete(args []string) error {
	fs := flag.NewFlagSet("store item-delete", flag.ContinueOnError)
	item := fs.String("item", "", "item id (required)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *item == "" {
		return fmt.Errorf("-item is required")
	}
	body, status, err := regCall(http.MethodDelete, "/v1/items/"+url.PathEscape(*item), nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdStoreBind(args []string) error {
	fs := flag.NewFlagSet("store bind", flag.ContinueOnError)
	store := fs.String("store", "", "store id (required)")
	contextKind := fs.String("context-kind", "", "collaboration | project (with -context-id)")
	contextID := fs.String("context-id", "", "the collaboration (interaction) id or project id")
	agent := fs.String("agent", "", "bind to an AGENT (by name): make this store available to the agent at runtime (ADR-0085 runtime grain)")
	skill := fs.String("skill", "", "package with a SKILL (by name): this store's items ship in every YNH bundle that carries the skill (ADR-0085)")
	item := fs.String("item", "", "item id — set to reference a single item (item-grain) instead of the whole store")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *store == "" {
		return fmt.Errorf("-store is required")
	}
	if *agent != "" && *skill != "" {
		return fmt.Errorf("-agent and -skill are mutually exclusive")
	}
	// -agent / -skill bind a whole store by resolving the name -> id (no UUIDs) and
	// posting context_kind=agent|skill. Both are mutually exclusive with -context-kind/
	// -context-id and with -item (only a whole store binds to an agent or skill).
	if *agent != "" || *skill != "" {
		if *contextKind != "" || *contextID != "" {
			return fmt.Errorf("-agent/-skill cannot be combined with -context-kind/-context-id")
		}
		if *item != "" {
			return fmt.Errorf("-item cannot be combined with -agent/-skill (a whole store binds)")
		}
		kind, name, resolve := "agent", *agent, resolveAgentIDByName
		if *skill != "" {
			kind, name, resolve = "skill", *skill, resolveSkillIDByName
		}
		ctxID, err := resolve(name)
		if err != nil {
			return err
		}
		req := map[string]string{"grain": "store", "context_kind": kind, "context_id": ctxID}
		body, status, err := regCall(http.MethodPost, "/v1/stores/"+url.PathEscape(*store)+"/bindings", req, nil)
		if err != nil {
			return err
		}
		return printOrFail(body, status)
	}
	if *contextKind == "" || *contextID == "" {
		return fmt.Errorf("-context-kind and -context-id are required (or use -agent <name>)")
	}
	req := map[string]string{"grain": "store", "context_kind": *contextKind, "context_id": *contextID}
	if *item != "" {
		req["grain"] = "item"
		req["item_id"] = *item
	}
	body, status, err := regCall(http.MethodPost, "/v1/stores/"+url.PathEscape(*store)+"/bindings", req, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdStoreUnbind(args []string) error {
	fs := flag.NewFlagSet("store unbind", flag.ContinueOnError)
	binding := fs.String("binding", "", "binding id (required)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *binding == "" {
		return fmt.Errorf("-binding is required")
	}
	body, status, err := regCall(http.MethodDelete, "/v1/bindings/"+url.PathEscape(*binding), nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}

func cmdStoreBindings(args []string) error {
	fs := flag.NewFlagSet("store bindings", flag.ContinueOnError)
	store := fs.String("store", "", "store id (required)")
	if _, err := parseArgs(fs, args, 0, 0, ""); err != nil {
		return err
	}
	if *store == "" {
		return fmt.Errorf("-store is required")
	}
	body, status, err := regCall(http.MethodGet, "/v1/stores/"+url.PathEscape(*store)+"/bindings", nil, nil)
	if err != nil {
		return err
	}
	return printOrFail(body, status)
}
