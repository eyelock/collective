package jira

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// everyRequest makes each kind of call the client has, against a Jira that
// answers each with status (0 for the status the call expects) and records the
// Authorization header of every request to the site.
func everyRequest(t *testing.T, creds map[string]string, status int) (headers map[string]string, errs map[string]error) {
	t.Helper()
	headers, errs = map[string]string{}, map[string]error{}
	creds["site_url"] = "https://acme.atlassian.invalid"
	c := NewClient(creds, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		code, body := status, "{}"
		switch r.URL.Host {
		case "auth.atlassian.com":
			code, body = http.StatusOK, `{"access_token":"oauth-access","expires_in":3600}`
		default:
			headers[r.Method] = r.Header.Get("Authorization")
			if code == 0 {
				code = map[string]int{
					http.MethodGet: http.StatusOK, http.MethodPost: http.StatusCreated,
					http.MethodPut: http.StatusNoContent, http.MethodDelete: http.StatusNoContent,
				}[r.Method]
			}
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})

	ctx := context.Background()
	_, _, errs[http.MethodGet] = c.ListProjects(ctx, 0, 1)
	_, errs[http.MethodPost] = c.AddComment(ctx, "P-1", "hi")
	errs[http.MethodPut] = c.UpdateComment(ctx, "P-1", "2", "hi")
	errs[http.MethodDelete] = c.DeleteComment(ctx, "P-1", "2")
	return headers, errs
}

func TestClient_AuthorizationOnEveryRequest(t *testing.T) {
	// base64("sam@example.com:api-token")
	const basic = "Basic c2FtQGV4YW1wbGUuY29tOmFwaS10b2tlbg=="
	for name, tc := range map[string]struct {
		creds map[string]string
		want  string
	}{
		"API token with its email": {map[string]string{"token": "api-token", "account_email": " sam@example.com "}, basic},
		"API token, no email":      {map[string]string{"token": "api-token"}, "Bearer api-token"},
		"OAuth":                    {map[string]string{"refresh_token": "r"}, "Bearer oauth-access"},
		"OAuth with a kept email":  {map[string]string{"refresh_token": "r", "account_email": "sam@example.com"}, "Bearer oauth-access"},
	} {
		headers, errs := everyRequest(t, tc.creds, 0)
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
			if headers[method] != tc.want || errs[method] != nil {
				t.Errorf("%s, %s: Authorization = %q (err %v), want %q", name, method, headers[method], errs[method], tc.want)
			}
		}
	}
}

func TestClient_RefusedTokenWithNoEmailSaysToAddOne(t *testing.T) {
	for name, tc := range map[string]struct {
		creds  map[string]string
		status int
		told   bool
	}{
		"401, no email":   {map[string]string{"token": "t"}, http.StatusUnauthorized, true},
		"403, no email":   {map[string]string{"token": "t"}, http.StatusForbidden, true},
		"500, no email":   {map[string]string{"token": "t"}, http.StatusInternalServerError, false},
		"401, with email": {map[string]string{"token": "t", "account_email": "sam@example.com"}, http.StatusUnauthorized, false},
		"401, OAuth":      {map[string]string{"refresh_token": "r"}, http.StatusUnauthorized, false},
	} {
		_, errs := everyRequest(t, tc.creds, tc.status)
		for method, err := range errs {
			if err == nil || strings.Contains(err.Error(), "add the account email") != tc.told {
				t.Errorf("%s, %s: err = %v", name, method, err)
			}
		}
	}
}
