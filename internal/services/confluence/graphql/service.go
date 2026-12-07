// Package graphql implements the Confluence administration settings that are
// available only through the Atlassian GraphQL gateway: site permissions,
// system operation roles, and the default space role assignments.
//
// The mutation semantics below were measured on a live site on 2026-12-07
// (plans/confluence-graphql-mutation-verification.json):
//
//   - setDefaultSpaceRoleAssignments upserts the listed principals and leaves
//     the other defaults alone; deleteDefaultSpaceRoleAssignments removes only
//     the listed principals. Neither touches existing spaces.
//   - updateSitePermission adds and removes operations per group as deltas.
//     A group whose last operation is removed leaves the list.
//   - confluence_setSystemOperationRoleConfiguration overrides one operation;
//     a null roleId clears the override.
//
// Repeating any of them was a no-op that still reported success. They are
// still sent once, without transport retries, because a retried attempt's
// outcome is lost behind the last response. Success alone never confirms a
// write: callers confirm with a read.
package graphql

import (
	"context"
	"fmt"

	gqlclient "github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence/graphql"
)

// pageSize is the page size requested from paginated connections.
const pageSize = 100

// inputVariable is the variable every mutation here takes its input in.
const inputVariable = "input"

// Service implements the GraphQL-backed Confluence settings.
type Service struct {
	client *gqlclient.Client
}

// NewService wraps a GraphQL client.
func NewService(client *gqlclient.Client) *Service {
	return &Service{client: client}
}

// Principal identifies a RoleAssignmentPrincipalInput.
type Principal struct {
	Type string
	ID   string
}

// DefaultSpaceRoleAssignment is one entry of defaultSpaceRoleAssignmentsAll.
type DefaultSpaceRoleAssignment struct {
	Principal   Principal
	DisplayName string
	RoleID      string
}

// principalTypes maps the SpaceRolePrincipal implementations to the
// RoleAssignmentPrincipalType values the mutations take. The response names
// the principal kind only through __typename. SpaceRoleGuestPrincipal has no
// counterpart in the input enum, so it is reported as GUEST, and a type not
// listed here is reported by its __typename rather than failing the whole
// list, which every default role resource reads.
var principalTypes = map[string]string{
	"SpaceRoleAccessClassPrincipal":     "ACCESS_CLASS",
	"ConfluenceSpaceRoleAgentPrincipal": "AGENT",
	"ConfluenceSpaceRoleAppPrincipal":   "APP",
	"SpaceRoleGroupPrincipal":           "GROUP",
	"SpaceRoleUserPrincipal":            "USER",
	"SpaceRoleGuestPrincipal":           "GUEST",
}

// GetDefaultSpaceRoleAssignments reads every default space role assignment.
func (s *Service) GetDefaultSpaceRoleAssignments(ctx context.Context) ([]DefaultSpaceRoleAssignment, error) {
	const operation = "DefaultSpaceRoleAssignments"
	const query = `query DefaultSpaceRoleAssignments($first: Int, $after: String) {
  defaultSpaceRoleAssignmentsAll(first: $first, after: $after) {
    nodes { principal { __typename principalId displayName } role { roleId } }
    pageInfo { hasNextPage endCursor }
  }
}`
	var assignments []DefaultSpaceRoleAssignment
	err := paginate(func(after *string) (pageInfo, error) {
		var data struct {
			Connection struct {
				Nodes []struct {
					Principal struct {
						Typename    string `json:"__typename"`
						PrincipalID string `json:"principalId"`
						DisplayName string `json:"displayName"`
					} `json:"principal"`
					Role *struct {
						RoleID string `json:"roleId"`
					} `json:"role"`
				} `json:"nodes"`
				PageInfo pageInfo `json:"pageInfo"`
			} `json:"defaultSpaceRoleAssignmentsAll"`
		}
		if err := s.client.Do(ctx, operation, query, map[string]any{"first": pageSize, "after": after}, &data); err != nil {
			return pageInfo{}, fmt.Errorf("read page: %w", err)
		}
		for _, node := range data.Connection.Nodes {
			principalType, ok := principalTypes[node.Principal.Typename]
			if !ok {
				principalType = node.Principal.Typename
			}
			if node.Role == nil {
				return pageInfo{}, fmt.Errorf("%s: principal %s has no role", operation, node.Principal.PrincipalID)
			}
			assignments = append(assignments, DefaultSpaceRoleAssignment{
				Principal:   Principal{Type: principalType, ID: node.Principal.PrincipalID},
				DisplayName: node.Principal.DisplayName,
				RoleID:      node.Role.RoleID,
			})
		}
		return data.Connection.PageInfo, nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	return assignments, nil
}

// SetDefaultSpaceRoleAssignment gives a principal a default role, replacing
// the role it had.
func (s *Service) SetDefaultSpaceRoleAssignment(ctx context.Context, principal Principal, roleID string) error {
	const operation = "SetDefaultSpaceRoleAssignments"
	const query = `mutation SetDefaultSpaceRoleAssignments($input: SetDefaultSpaceRoleAssignmentsInput!) {
  setDefaultSpaceRoleAssignments(input: $input) { success errors { message } }
}`
	input := map[string]any{"spaceRoleAssignmentList": []any{map[string]any{
		"principal": principalInput(principal), "roleId": roleID,
	}}}
	var data struct {
		Payload gqlclient.Payload `json:"setDefaultSpaceRoleAssignments"`
	}
	if err := s.client.Mutate(ctx, operation, query, map[string]any{inputVariable: input}, &data); err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return wrapPayload(operation, data.Payload)
}

// DeleteDefaultSpaceRoleAssignment removes a principal's default role.
func (s *Service) DeleteDefaultSpaceRoleAssignment(ctx context.Context, principal Principal) error {
	const operation = "DeleteDefaultSpaceRoleAssignments"
	const query = `mutation DeleteDefaultSpaceRoleAssignments($input: DeleteDefaultSpaceRoleAssignmentsInput!) {
  deleteDefaultSpaceRoleAssignments(input: $input) { success errors { message } }
}`
	input := map[string]any{"principalsList": []any{principalInput(principal)}}
	var data struct {
		Payload gqlclient.Payload `json:"deleteDefaultSpaceRoleAssignments"`
	}
	if err := s.client.Mutate(ctx, operation, query, map[string]any{inputVariable: input}, &data); err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return wrapPayload(operation, data.Payload)
}

func principalInput(principal Principal) map[string]any {
	return map[string]any{"principalId": principal.ID, "principalType": principal.Type}
}

// SiteOperation is an OperationCheckResult: an operation on a target type,
// such as create on space.
type SiteOperation struct {
	Operation  string
	TargetType string
}

// SitePermissionGroup is one group of sitePermissions.groups.
type SitePermissionGroup struct {
	ID         string
	Name       string
	Operations []SiteOperation
}

// GetSitePermissionGroups reads every group that holds a site permission.
func (s *Service) GetSitePermissionGroups(ctx context.Context) ([]SitePermissionGroup, error) {
	const operation = "SitePermissionGroups"
	const query = `query SitePermissionGroups($first: Int, $after: String) {
  sitePermissions {
    groups(first: $first, after: $after) {
      nodes { id name operations { operation targetType } }
      pageInfo { hasNextPage endCursor }
    }
  }
}`
	var groups []SitePermissionGroup
	err := paginate(func(after *string) (pageInfo, error) {
		var data struct {
			SitePermissions *struct {
				Groups *struct {
					Nodes []struct {
						ID         string `json:"id"`
						Name       string `json:"name"`
						Operations []struct {
							Operation  string `json:"operation"`
							TargetType string `json:"targetType"`
						} `json:"operations"`
					} `json:"nodes"`
					PageInfo pageInfo `json:"pageInfo"`
				} `json:"groups"`
			} `json:"sitePermissions"`
		}
		if err := s.client.Do(ctx, operation, query, map[string]any{"first": pageSize, "after": after}, &data); err != nil {
			return pageInfo{}, fmt.Errorf("read page: %w", err)
		}
		if data.SitePermissions == nil || data.SitePermissions.Groups == nil {
			return pageInfo{}, fmt.Errorf("%s: response had no groups", operation)
		}
		for _, node := range data.SitePermissions.Groups.Nodes {
			group := SitePermissionGroup{ID: node.ID, Name: node.Name}
			for _, op := range node.Operations {
				group.Operations = append(group.Operations, SiteOperation(op))
			}
			groups = append(groups, group)
		}
		return data.SitePermissions.Groups.PageInfo, nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	return groups, nil
}

// AddSitePermissionGroupOperations grants operations to a group. Operations it
// already holds are left as they are.
func (s *Service) AddSitePermissionGroupOperations(ctx context.Context, groupID string, operations []SiteOperation) error {
	return s.updateSitePermission(ctx, "permissionsToAdd", groupID, operations)
}

// RemoveSitePermissionGroupOperations revokes operations from a group.
// Operations it does not hold are ignored.
func (s *Service) RemoveSitePermissionGroupOperations(ctx context.Context, groupID string, operations []SiteOperation) error {
	return s.updateSitePermission(ctx, "permissionsToRemove", groupID, operations)
}

func (s *Service) updateSitePermission(ctx context.Context, field, groupID string, operations []SiteOperation) error {
	const operation = "UpdateSitePermission"
	if len(operations) == 0 {
		return nil
	}
	// The payload is the whole SitePermission object; the minimal scalar
	// selection keeps the response small, and the caller confirms with its
	// own read.
	const query = `mutation UpdateSitePermission($input: SitePermissionInput!) {
  updateSitePermission(input: $input) { anonymousAccessDSPBlocked }
}`
	type operationInput struct {
		Operation  string `json:"operation"`
		TargetType string `json:"targetType"`
	}
	type groupInput struct {
		ID         string           `json:"id"`
		Operations []operationInput `json:"operations"`
	}
	group := groupInput{ID: groupID}
	for _, op := range operations {
		group.Operations = append(group.Operations, operationInput(op))
	}
	input := map[string]any{field: map[string]any{"groups": []groupInput{group}}}
	var data struct {
		Result *struct{} `json:"updateSitePermission"`
	}
	if err := s.client.Mutate(ctx, operation, query, map[string]any{inputVariable: input}, &data); err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	if data.Result == nil {
		return fmt.Errorf("%s: response had no result", operation)
	}
	return nil
}

// SystemOperationRoleConfiguration is one ConfluenceSystemOperationRoleConfiguration.
type SystemOperationRoleConfiguration struct {
	SystemOperation string
	Description     string
	RoleID          *string
	DefaultRoleID   string
}

// GetSystemOperationRoleConfigurations reads the role of every system
// operation.
func (s *Service) GetSystemOperationRoleConfigurations(ctx context.Context) ([]SystemOperationRoleConfiguration, error) {
	const operation = "SystemOperationRoleConfigurations"
	const query = `query SystemOperationRoleConfigurations($cloudId: ID!) {
  confluence_systemOperationRoleConfigurations(cloudId: $cloudId) { systemOperation description roleId defaultRoleId }
}`
	cloudID, err := s.client.CloudID(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	var data struct {
		Configurations []*struct {
			SystemOperation string  `json:"systemOperation"`
			Description     string  `json:"description"`
			RoleID          *string `json:"roleId"`
			DefaultRoleID   string  `json:"defaultRoleId"`
		} `json:"confluence_systemOperationRoleConfigurations"`
	}
	if err := s.client.Do(ctx, operation, query, map[string]any{"cloudId": cloudID}, &data); err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	configurations := make([]SystemOperationRoleConfiguration, 0, len(data.Configurations))
	for _, c := range data.Configurations {
		if c == nil {
			continue
		}
		configurations = append(configurations, SystemOperationRoleConfiguration(*c))
	}
	return configurations, nil
}

// SetSystemOperationRoleConfiguration overrides the role of a system
// operation, or clears the override when roleID is nil.
func (s *Service) SetSystemOperationRoleConfiguration(ctx context.Context, systemOperation string, roleID *string) error {
	const operation = "SetSystemOperationRoleConfiguration"
	const query = `mutation SetSystemOperationRoleConfiguration($cloudId: ID!, $input: ConfluenceSetSystemOperationRoleConfigurationInput!) {
  confluence_setSystemOperationRoleConfiguration(cloudId: $cloudId, input: $input) { success errors { message } }
}`
	cloudID, err := s.client.CloudID(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	input := map[string]any{"systemOperation": systemOperation, "roleId": roleID}
	var data struct {
		Payload gqlclient.Payload `json:"confluence_setSystemOperationRoleConfiguration"`
	}
	if err := s.client.Mutate(ctx, operation, query, map[string]any{"cloudId": cloudID, inputVariable: input}, &data); err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return wrapPayload(operation, data.Payload)
}

type pageInfo struct {
	HasNextPage bool    `json:"hasNextPage"`
	EndCursor   *string `json:"endCursor"`
}

// paginate calls fetch with each page's cursor until a page reports no next
// page. A cursor that does not advance would loop forever, so it is an error.
func paginate(fetch func(after *string) (pageInfo, error)) error {
	var after *string
	seen := map[string]bool{}
	for {
		page, err := fetch(after)
		if err != nil {
			return err
		}
		if !page.HasNextPage {
			return nil
		}
		if page.EndCursor == nil || seen[*page.EndCursor] {
			return fmt.Errorf("pagination did not advance")
		}
		seen[*page.EndCursor] = true
		after = page.EndCursor
	}
}

// wrapPayload adds the operation to a payload that did not succeed.
func wrapPayload(operation string, payload gqlclient.Payload) error {
	if err := payload.Check(operation); err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return nil
}
