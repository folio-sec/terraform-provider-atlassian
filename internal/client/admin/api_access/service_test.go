package apiaccess

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client/admin"
)

type roundTripFunc func(*http.Request) *http.Response

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request), nil
}

func testService(t *testing.T, handler func(*http.Request) *http.Response) *Service {
	t.Helper()
	baseURL, err := url.Parse("https://example.test")
	if err != nil {
		t.Fatal(err)
	}
	transport, err := admin.NewWithBaseURL(baseURL, "key", &http.Client{Transport: roundTripFunc(handler)})
	if err != nil {
		t.Fatal(err)
	}
	service, err := NewService(transport)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func response(request *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    request,
	}
}

// listJSON follows the measured response: links is an empty object on the
// last page, items carry no description or createdById, and status is
// capitalized. The second item drops the optional fields, which measured items
// always carried, only to cover how absent fields decode.
const listJSON = `{
	"links": {},
	"items": [
		{"atlassianId": "712020:aaaaaaaa-0000-0000-0000-000000000001", "id": "712020:aaaaaaaa-0000-0000-0000-000000000001",
		 "email": "automation@serviceaccount.atlassian.com", "displayName": "automation", "picture": null,
		 "container": "ari:cloud:platform::org/org-1", "updatedAt": 1764642980899, "status": "Active"},
		{"atlassianId": "712020:aaaaaaaa-0000-0000-0000-000000000002", "id": "712020:aaaaaaaa-0000-0000-0000-000000000002",
		 "displayName": "automation", "status": "Active"}
	],
	"total": 2
}`

func TestListServiceAccounts(t *testing.T) {
	t.Parallel()
	service := testService(t, func(request *http.Request) *http.Response {
		if request.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", request.Method)
		}
		if got, want := request.URL.Path, "/admin/api-access/v1/orgs/org-1/service-accounts"; got != want {
			t.Errorf("path = %s, want %s", got, want)
		}
		if request.URL.RawQuery != "" {
			t.Errorf("query = %q, want none", request.URL.RawQuery)
		}
		if got := request.Header.Get("Authorization"); got != "Bearer key" {
			t.Errorf("Authorization = %q, want the Admin API key", got)
		}
		return response(request, http.StatusOK, listJSON)
	})
	accounts, err := service.ListServiceAccounts(context.Background(), "org-1")
	if err != nil {
		t.Fatalf("ListServiceAccounts() error = %v", err)
	}
	if len(accounts) != 2 {
		t.Fatalf("len(accounts) = %d, want 2", len(accounts))
	}
	first := accounts[0]
	if first.DisplayName != "automation" || first.Email == nil || *first.Email != "automation@serviceaccount.atlassian.com" {
		t.Errorf("first account = %#v", first)
	}
	if first.UpdatedAt == nil || *first.UpdatedAt != 1764642980899 {
		t.Errorf("updatedAt = %v, want 1764642980899", first.UpdatedAt)
	}
	if !first.Picture.IsNull() {
		t.Errorf("picture = %#v, want explicit null", first.Picture)
	}
	if accounts[1].Email != nil || accounts[1].UpdatedAt != nil {
		t.Errorf("second account = %#v, want absent optional fields left nil", accounts[1])
	}
}

func TestListServiceAccountsEmpty(t *testing.T) {
	t.Parallel()
	service := testService(t, func(request *http.Request) *http.Response {
		return response(request, http.StatusOK, `{"links":{},"items":[],"total":0}`)
	})
	accounts, err := service.ListServiceAccounts(context.Background(), "org-1")
	if err != nil {
		t.Fatalf("ListServiceAccounts() error = %v", err)
	}
	if accounts == nil || len(accounts) != 0 {
		t.Fatalf("accounts = %#v, want an empty, non-nil slice", accounts)
	}
}

func TestListServiceAccountsRejectsIncompleteResponses(t *testing.T) {
	t.Parallel()
	account := `{"atlassianId":"712020:a","id":"712020:a","displayName":"a","status":"Active"}`
	tests := []struct {
		name string
		body string
		want string
	}{
		{name: "next page", body: `{"links":{"next":"https://elsewhere.test/page2"},"items":[` + account + `],"total":2}`, want: "next page"},
		{name: "next page with matching total", body: `{"links":{"next":"/page2"},"items":[` + account + `],"total":1}`, want: "next page"},
		{name: "total larger than items", body: `{"links":{},"items":[` + account + `],"total":3}`, want: "reported 3"},
		{name: "missing total", body: `{"links":{},"items":[` + account + `]}`, want: "without total"},
		{name: "null items", body: `{"links":{},"items":null,"total":0}`, want: "without items"},
		{name: "missing links", body: `{"items":[],"total":0}`, want: "without links"},
		{name: "empty object", body: `{}`, want: "without links"},
		{name: "null body", body: `null`, want: "without links"},
		{name: "item without id", body: `{"links":{},"items":[{"atlassianId":"","id":"","displayName":"a","status":"Active"}],"total":1}`, want: "without id"},
		{name: "duplicate id", body: `{"links":{},"items":[` + account + `,` + account + `],"total":2}`, want: "more than once"},
		{name: "not an object", body: `[]`, want: "decode"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			requests := 0
			service := testService(t, func(request *http.Request) *http.Response {
				requests++
				return response(request, http.StatusOK, tt.body)
			})
			_, err := service.ListServiceAccounts(context.Background(), "org-1")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("ListServiceAccounts() error = %v, want it to mention %q", err, tt.want)
			}
			if requests != 1 {
				t.Errorf("requests = %d, want 1 (the next link must not be followed)", requests)
			}
		})
	}
}

func TestListServiceAccountsHTTPError(t *testing.T) {
	t.Parallel()
	service := testService(t, func(request *http.Request) *http.Response {
		return response(request, http.StatusForbidden, `{"message":"User has no permission to access resource."}`)
	})
	_, err := service.ListServiceAccounts(context.Background(), "org-1")
	var httpErr *admin.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusForbidden {
		t.Fatalf("ListServiceAccounts() error = %v, want HTTPError 403", err)
	}
	if !strings.Contains(httpErr.Body, "no permission") {
		t.Errorf("HTTPError body = %q, want the response body kept", httpErr.Body)
	}
}
