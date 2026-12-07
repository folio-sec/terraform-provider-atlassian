package organization

import (
	"context"
	"fmt"
	"net/http"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client/admin/organization/generated"
)

// RoleAssignmentFilter holds the query filters shared by getUserRoleAssignments
// and getGroupRoleAssignments. An empty slice sends no filter.
type RoleAssignmentFilter struct {
	DirectoryIDs   []string
	ResourceOwners []string
	ResourceIDs    []string
	RoleIDs        []string
}

func optionalList(values []string) *[]string {
	if len(values) == 0 {
		return nil
	}
	return &values
}

// GetUserRoleAssignments follows every page of getUserRoleAssignments.
func (s *Service) GetUserRoleAssignments(ctx context.Context, organizationID, directoryID, accountID string, filter RoleAssignmentFilter) ([]generated.MultiDirectoryUserRoleAssignment, error) {
	const operation = "get user role assignments"
	limit := pageLimit
	params := generated.GetUserRoleAssignmentsParams{
		Limit:          &limit,
		DirectoryIds:   optionalList(filter.DirectoryIDs),
		ResourceOwners: optionalList(filter.ResourceOwners),
		ResourceIds:    optionalList(filter.ResourceIDs),
		RoleIds:        optionalList(filter.RoleIDs),
	}
	assignments := []generated.MultiDirectoryUserRoleAssignment{}
	seenCursors := map[string]struct{}{}
	for {
		response, err := s.client.GetUserRoleAssignmentsWithResponse(ctx, organizationID, directoryID, accountID, &params)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", operation, err)
		}
		if response.StatusCode() != http.StatusOK {
			return nil, fmt.Errorf("%s: %w", operation, responseError(response.HTTPResponse, response.Body))
		}
		if response.JSON200 == nil {
			return nil, fmt.Errorf("%s: API returned an invalid success response", operation)
		}
		if response.JSON200.Data != nil {
			assignments = append(assignments, *response.JSON200.Data...)
		}
		next := nextCursor(response.JSON200.Links)
		if next == "" {
			return assignments, nil
		}
		if _, exists := seenCursors[next]; exists {
			return nil, fmt.Errorf("%s: API returned repeated pagination cursor %q", operation, next)
		}
		seenCursors[next] = struct{}{}
		// The API discards every other parameter when a cursor is present.
		params = generated.GetUserRoleAssignmentsParams{Cursor: &next}
	}
}

// GetGroupRoleAssignments follows every page of getGroupRoleAssignments.
func (s *Service) GetGroupRoleAssignments(ctx context.Context, organizationID, directoryID, groupID string, filter RoleAssignmentFilter) ([]generated.MultiDirectoryGroupRoleAssignment, error) {
	const operation = "get group role assignments"
	limit := pageLimit
	params := generated.GetGroupRoleAssignmentsParams{
		Limit:          &limit,
		DirectoryIds:   optionalList(filter.DirectoryIDs),
		ResourceOwners: optionalList(filter.ResourceOwners),
		ResourceIds:    optionalList(filter.ResourceIDs),
		RoleIds:        optionalList(filter.RoleIDs),
	}
	assignments := []generated.MultiDirectoryGroupRoleAssignment{}
	seenCursors := map[string]struct{}{}
	for {
		response, err := s.client.GetGroupRoleAssignmentsWithResponse(ctx, organizationID, directoryID, groupID, &params)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", operation, err)
		}
		if response.StatusCode() != http.StatusOK {
			return nil, fmt.Errorf("%s: %w", operation, responseError(response.HTTPResponse, response.Body))
		}
		if response.JSON200 == nil {
			return nil, fmt.Errorf("%s: API returned an invalid success response", operation)
		}
		if response.JSON200.Data != nil {
			assignments = append(assignments, *response.JSON200.Data...)
		}
		next := nextCursor(response.JSON200.Links)
		if next == "" {
			return assignments, nil
		}
		if _, exists := seenCursors[next]; exists {
			return nil, fmt.Errorf("%s: API returned repeated pagination cursor %q", operation, next)
		}
		seenCursors[next] = struct{}{}
		params = generated.GetGroupRoleAssignmentsParams{Cursor: &next}
	}
}
