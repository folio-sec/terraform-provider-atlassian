package organization

import (
	"context"
	"fmt"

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

// collectRoleAssignments follows every page. Later pages carry only the cursor,
// because the API discards every other parameter when a cursor is present.
func collectRoleAssignments[Params, Item any](ctx context.Context, operation string, first Params, page func(context.Context, Params) (searchPage[Item], error), withCursor func(string) Params) ([]Item, error) {
	items, err := collectSearchPages(ctx, operation, first, page, func(params *Params, cursor string) { *params = withCursor(cursor) },
		func(item Item) (Item, error) { return item, nil })
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []Item{}
	}
	return items, nil
}

// GetUserRoleAssignments follows every page of getUserRoleAssignments.
func (s *Service) GetUserRoleAssignments(ctx context.Context, organizationID, directoryID, accountID string, filter RoleAssignmentFilter) ([]generated.MultiDirectoryUserRoleAssignment, error) {
	limit := pageLimit
	first := generated.GetUserRoleAssignmentsParams{Limit: &limit, DirectoryIds: optionalList(filter.DirectoryIDs), ResourceOwners: optionalList(filter.ResourceOwners), ResourceIds: optionalList(filter.ResourceIDs), RoleIds: optionalList(filter.RoleIDs)}
	page := func(ctx context.Context, params generated.GetUserRoleAssignmentsParams) (searchPage[generated.MultiDirectoryUserRoleAssignment], error) {
		return s.userRoleAssignmentPage(ctx, organizationID, directoryID, accountID, params)
	}
	return collectRoleAssignments(ctx, "get user role assignments", first, page, func(cursor string) generated.GetUserRoleAssignmentsParams {
		return generated.GetUserRoleAssignmentsParams{Cursor: &cursor}
	})
}

func (s *Service) userRoleAssignmentPage(ctx context.Context, organizationID, directoryID, accountID string, params generated.GetUserRoleAssignmentsParams) (searchPage[generated.MultiDirectoryUserRoleAssignment], error) {
	response, err := s.client.GetUserRoleAssignmentsWithResponse(ctx, organizationID, directoryID, accountID, &params)
	if err != nil {
		return searchPage[generated.MultiDirectoryUserRoleAssignment]{}, fmt.Errorf("request user role assignment page: %w", err)
	}
	return checkedSearchPage(response.StatusCode(), response.HTTPResponse, response.Body, response.JSON200,
		func(page *generated.MultiDirectoryUserRoleAssignmentPage) ([]generated.MultiDirectoryUserRoleAssignment, *generated.LinkPageCursor) {
			return derefList(page.Data), page.Links
		})
}

// GetGroupRoleAssignments follows every page of getGroupRoleAssignments.
func (s *Service) GetGroupRoleAssignments(ctx context.Context, organizationID, directoryID, groupID string, filter RoleAssignmentFilter) ([]generated.MultiDirectoryGroupRoleAssignment, error) {
	limit := pageLimit
	first := generated.GetGroupRoleAssignmentsParams{Limit: &limit, DirectoryIds: optionalList(filter.DirectoryIDs), ResourceOwners: optionalList(filter.ResourceOwners), ResourceIds: optionalList(filter.ResourceIDs), RoleIds: optionalList(filter.RoleIDs)}
	page := func(ctx context.Context, params generated.GetGroupRoleAssignmentsParams) (searchPage[generated.MultiDirectoryGroupRoleAssignment], error) {
		return s.groupRoleAssignmentPage(ctx, organizationID, directoryID, groupID, params)
	}
	return collectRoleAssignments(ctx, "get group role assignments", first, page, func(cursor string) generated.GetGroupRoleAssignmentsParams {
		return generated.GetGroupRoleAssignmentsParams{Cursor: &cursor}
	})
}

func (s *Service) groupRoleAssignmentPage(ctx context.Context, organizationID, directoryID, groupID string, params generated.GetGroupRoleAssignmentsParams) (searchPage[generated.MultiDirectoryGroupRoleAssignment], error) {
	response, err := s.client.GetGroupRoleAssignmentsWithResponse(ctx, organizationID, directoryID, groupID, &params)
	if err != nil {
		return searchPage[generated.MultiDirectoryGroupRoleAssignment]{}, fmt.Errorf("request group role assignment page: %w", err)
	}
	return checkedSearchPage(response.StatusCode(), response.HTTPResponse, response.Body, response.JSON200,
		func(page *generated.MultiDirectoryGroupRoleAssignmentPage) ([]generated.MultiDirectoryGroupRoleAssignment, *generated.LinkPageCursor) {
			return derefList(page.Data), page.Links
		})
}

func derefList[T any](values *[]T) []T {
	if values == nil {
		return nil
	}
	return *values
}
