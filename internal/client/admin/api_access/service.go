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

// Service implements the API Access API. It is separate from the Organization
// and Control APIs because it is versioned under its own base path and has its
// own schemas, even though all three use the same Admin API credential.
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
// The operation takes no filter, cursor or page-size parameter. Its response
// nevertheless carries links.next and total. Paging was never observed: the
// organizations measured held at most two accounts and answered with
// links {} and a total equal to the number of items. The next link is a full
// URL chosen by the server, and following it would send the Admin API key
// wherever it points, so it is not followed. A response that announces another
// page, or whose total disagrees with the items it carries, is an error rather
// than a silently truncated list.
func (s *Service) ListServiceAccounts(ctx context.Context, organizationID string) ([]generated.ServiceAccount, error) {
	response, err := s.client.ListServiceAccounts(ctx, organizationID)
	body, err := responseBody(response, err, http.StatusOK)
	if err != nil {
		return nil, err
	}
	// links, items and total are required by the specification. Decoding
	// alone would turn {} or null into an empty list, which would read as an
	// organization without service accounts, so their presence is checked
	// first.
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
	if page.Items == nil {
		page.Items = []generated.ServiceAccount{}
	}
	return page.Items, nil
}
