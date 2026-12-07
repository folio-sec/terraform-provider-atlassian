// Package apiaccess wraps the Atlassian API Access API, which covers service
// accounts and the credentials issued to them.
package apiaccess

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client/admin"
	"github.com/folio-sec/terraform-provider-atlassian/internal/client/admin/api_access/generated"
)

// Service implements the API Access API, which shares the Admin API key but has
// its own base path and schemas.
type Service struct {
	client generated.ClientInterface
}

func NewService(client *admin.Client) (*Service, error) {
	generatedClient, err := generated.NewClient(
		client.BaseURL("admin/api-access/v1"),
		generated.WithHTTPClient(client.HTTPClient()),
		generated.WithRequestEditorFn(client.EditRequest),
	)
	if err != nil {
		return nil, fmt.Errorf("configure API Access client: %w", err)
	}
	return &Service{client: generatedClient}, nil
}

func responseBody(response *http.Response, requestErr error, expected int) ([]byte, error) {
	if requestErr != nil {
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		return nil, fmt.Errorf("API Access request: %w", requestErr)
	}
	if response == nil || response.Body == nil {
		return nil, fmt.Errorf("API Access request returned no response")
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("read API Access response: %w", err)
	}
	if response.StatusCode != expected {
		return nil, &admin.HTTPError{
			StatusCode: response.StatusCode,
			Method:     response.Request.Method,
			URL:        response.Request.URL.String(),
			Body:       strings.TrimSpace(string(body)),
		}
	}
	return body, nil
}

// ListServiceAccounts returns every service account in the organization.
//
// The response carries links.next and total although the operation takes no
// cursor, and paging was never observed (at most two accounts measured).
// links.next is a server-chosen URL that would receive the Admin API key, so
// it is not followed: another page, or a total that disagrees with the items,
// is an error instead of a truncated list.
func (s *Service) ListServiceAccounts(ctx context.Context, organizationID string) ([]generated.ServiceAccount, error) {
	response, err := s.client.ListServiceAccounts(ctx, organizationID)
	body, err := responseBody(response, err, http.StatusOK)
	if err != nil {
		return nil, err
	}
	// Without this, {} or null would decode as an organization with no
	// service accounts.
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("decode service accounts: %w", err)
	}
	for _, field := range []string{"links", "items", "total"} {
		if value, ok := envelope[field]; !ok || string(value) == "null" {
			return nil, fmt.Errorf("API returned a service account list without %s", field)
		}
	}
	var page generated.ServiceAccountListResponse
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, fmt.Errorf("decode service accounts: %w", err)
	}
	if next, err := page.Links.Next.Get(); err == nil && strings.TrimSpace(next) != "" {
		return nil, fmt.Errorf("API returned a next page of service accounts, which this provider does not follow")
	}
	if page.Total != len(page.Items) {
		return nil, fmt.Errorf("API reported %d service accounts but returned %d", page.Total, len(page.Items))
	}
	seen := make(map[string]bool, len(page.Items))
	for _, account := range page.Items {
		if strings.TrimSpace(account.Id) == "" {
			return nil, fmt.Errorf("API returned a service account without id")
		}
		if seen[account.Id] {
			return nil, fmt.Errorf("API returned service account %q more than once", account.Id)
		}
		seen[account.Id] = true
	}
	return page.Items, nil
}
