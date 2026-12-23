package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// identityStore is the slice of store that check-identities consumes.
type identityStore interface {
	GetCollective(ctx context.Context, slug string) (collectiveRow, error)
	ExistingPartner(ctx context.Context, collectiveID, username string) (*partnerRow, error)
	Close()
}

// openIdentityStore is swapped by tests to inject a fake identityStore.
var openIdentityStore = func(ctx context.Context, databaseURL string) (identityStore, error) {
	return newStore(ctx, databaseURL)
}

// userPageSize is how many accounts are read from Keycloak per request.
const userPageSize = 100

type kcAccount struct {
	ID         string              `json:"id"`
	Username   string              `json:"username"`
	Attributes map[string][]string `json:"attributes"`
}

// effectivePartnerID is the identity the platform takes from this account's
// token: the partner_id attribute, else the account's own id (libs/auth falls
// back to sub).
func (a kcAccount) effectivePartnerID() string {
	if v := a.Attributes["partner_id"]; len(v) > 0 && v[0] != "" {
		return v[0]
	}
	return a.ID
}

// runCheckIdentities compares every account in a realm with the partners row of
// the same username in that collective (the realm name is the collective slug).
// It changes nothing unless --repair is given, and returns an error, so the
// command exits non-zero, while any difference is left.
func runCheckIdentities(ctx context.Context, args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("check-identities", flag.ContinueOnError)
	keycloakFlag := fs.String("keycloak-base", cfg.keycloakBase, "Keycloak base URL")
	realmFlag := fs.String("realm", cfg.realm, "the realm to check; also the collective slug")
	dbFlag := fs.String("database-url", cfg.databaseURL, "Postgres DATABASE_URL")
	repair := fs.Bool("repair", false, "set each differing partner_id back to the database value and end that account's sessions")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg.keycloakBase = *keycloakFlag
	cfg.realm = strings.TrimSpace(*realmFlag)
	if cfg.realm == "" {
		return fmt.Errorf("--realm must not be empty")
	}
	if err := cfg.requireAdminPass(); err != nil {
		return err
	}

	kc, err := newKeycloakClient(ctx, cfg)
	if err != nil {
		return err
	}
	st, err := openIdentityStore(ctx, *dbFlag)
	if err != nil {
		return err
	}
	defer st.Close()
	coll, err := st.GetCollective(ctx, cfg.realm)
	if err != nil {
		return fmt.Errorf("resolve collective %q: %w", cfg.realm, err)
	}

	// A repair only holds if the member cannot write the attribute again.
	policyErr := kc.VerifyUnmanagedAttributes(ctx)
	if policyErr != nil {
		if *repair {
			return fmt.Errorf("nothing changed, run realm-init first: %w", policyErr)
		}
		fmt.Printf("✗ realm %q: %v (run realm-init)\n", cfg.realm, policyErr)
	}

	accounts, err := kc.listAccounts(ctx)
	if err != nil {
		return err
	}

	differences, repaired := 0, 0
	for _, a := range accounts {
		partner, err := st.ExistingPartner(ctx, coll.ID, a.Username)
		if err != nil {
			return fmt.Errorf("look up partner %q: %w", a.Username, err)
		}
		effective := a.effectivePartnerID()
		if partner == nil {
			differences++
			fmt.Printf("✗ %s (account %s): no partners row; effective partner_id %s. Not repairable: disable or delete the account, or create its row\n",
				a.Username, a.ID, effective)
			continue
		}
		if effective == partner.PartnerID && len(a.Attributes["partner_id"]) <= 1 {
			continue
		}
		differences++
		fmt.Printf("✗ %s (account %s): partner_id %q, expected %s\n", a.Username, a.ID, a.Attributes["partner_id"], partner.PartnerID)
		if !*repair {
			continue
		}
		if err := kc.setPartnerID(ctx, a.ID, partner.PartnerID); err != nil {
			return fmt.Errorf("repair %q: %w", a.Username, err)
		}
		if err := kc.logoutUser(ctx, a.ID); err != nil {
			return fmt.Errorf("repair %q: partner_id is corrected but its sessions are NOT ended, end them in the admin console: %w", a.Username, err)
		}
		repaired++
		fmt.Printf("  • repaired %s and ended its sessions\n", a.Username)
	}

	fmt.Printf("\nchecked %d account(s) in realm %q: %d difference(s), %d repaired\n", len(accounts), cfg.realm, differences, repaired)
	switch {
	case differences > repaired && *repair:
		return fmt.Errorf("%d difference(s) could not be repaired", differences-repaired)
	case differences > 0 && !*repair:
		return fmt.Errorf("%d difference(s) found; nothing was changed (--repair corrects partner_id)", differences)
	case policyErr != nil:
		return policyErr
	}
	return nil
}

// listAccounts reads every account in the realm, a page at a time. It reads all
// of them before anything is changed, so a repair cannot shift the pages.
func (kc *keycloakClient) listAccounts(ctx context.Context) ([]kcAccount, error) {
	var all []kcAccount
	for {
		u := kc.base + "/admin/realms/" + url.PathEscape(kc.realm) + "/users?briefRepresentation=false&first=" +
			strconv.Itoa(len(all)) + "&max=" + strconv.Itoa(userPageSize)
		raw, err := kc.getRaw(ctx, u)
		if err != nil {
			return nil, fmt.Errorf("list accounts: %w", err)
		}
		var page []kcAccount
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("list accounts: %w", err)
		}
		if len(page) == 0 {
			return all, nil
		}
		all = append(all, page...)
	}
}

// setPartnerID writes the partner_id attribute, keeping the rest of the account,
// and reads it back.
func (kc *keycloakClient) setPartnerID(ctx context.Context, userID, partnerID string) error {
	userURL := kc.base + "/admin/realms/" + url.PathEscape(kc.realm) + "/users/" + url.PathEscape(userID)
	cur, err := kc.getJSON(ctx, userURL)
	if err != nil {
		return fmt.Errorf("read account: %w", err)
	}
	attrs, _ := cur["attributes"].(map[string]any)
	if attrs == nil {
		attrs = map[string]any{}
	}
	attrs["partner_id"] = []string{partnerID}
	cur["attributes"] = attrs
	if err := kc.putJSON(ctx, userURL, cur); err != nil {
		return fmt.Errorf("write partner_id: %w", err)
	}
	raw, err := kc.getRaw(ctx, userURL)
	if err != nil {
		return fmt.Errorf("re-read account: %w", err)
	}
	var got kcAccount
	if err := json.Unmarshal(raw, &got); err != nil {
		return fmt.Errorf("re-read account: %w", err)
	}
	if v := got.Attributes["partner_id"]; len(v) != 1 || v[0] != partnerID {
		return fmt.Errorf("partner_id is %q after the write, want %s", v, partnerID)
	}
	return nil
}

// logoutUser ends every session of one account.
func (kc *keycloakClient) logoutUser(ctx context.Context, userID string) error {
	u := kc.base + "/admin/realms/" + url.PathEscape(kc.realm) + "/users/" + url.PathEscape(userID) + "/logout"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+kc.token)
	resp, err := kc.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("logout returned %d: %s", resp.StatusCode, errorDescription(body))
	}
	return nil
}
