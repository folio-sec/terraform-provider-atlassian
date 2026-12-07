package organization

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGetUserRoleAssignmentsSendsFiltersAndFollowsPages(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	service := newTestService(t, func(r *http.Request) *http.Response {
		if r.URL.Path != "/admin/v2/orgs/org/directories/directory/users/account/role-assignments" {
			t.Errorf("path = %q", r.URL.Path)
		}
		query := r.URL.Query()
		switch calls.Add(1) {
		case 1:
			for key, want := range map[string][]string{
				"limit":          {"100"},
				"directoryIds":   {"d1"},
				"resourceOwners": {"confluence"},
				"resourceIds":    {"ari:cloud:confluence::site/1", "ari:cloud:confluence::site/2"},
				"roleIds":        {"atlassian/user"},
			} {
				if got := query[key]; !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %#v, want %#v", key, got, want)
				}
			}
			return jsonResponse(r, http.StatusOK, `{"data":[{"resourceId":"ari:cloud:confluence::site/1","resourceOwner":"confluence","directoryId":"d1","userDirectoryStatus":"active","roleAssignments":[{"role":"atlassian/user","roleAssignmentMethods":["direct","group_direct"]}]}],"links":{"next":"page-2"}}`)
		case 2:
			// The API discards other parameters when a cursor is present.
			if got := query.Encode(); got != "cursor=page-2" {
				t.Errorf("second-page query = %q, want only the cursor", got)
			}
			return jsonResponse(r, http.StatusOK, `{"data":[{"resourceId":"ari:cloud:platform::org/org","directoryId":null,"roleAssignments":[{"role":"atlassian/org-admin","roleAssignmentMethods":["direct"]}]}],"links":{}}`)
		default:
			t.Error("unexpected extra request")
			return jsonResponse(r, http.StatusInternalServerError, "")
		}
	})
	assignments, err := service.GetUserRoleAssignments(context.Background(), "org", "directory", "account", RoleAssignmentFilter{
		DirectoryIDs:   []string{"d1"},
		ResourceOwners: []string{"confluence"},
		ResourceIDs:    []string{"ari:cloud:confluence::site/1", "ari:cloud:confluence::site/2"},
		RoleIDs:        []string{"atlassian/user"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(assignments) != 2 {
		t.Fatalf("len(assignments) = %d, want 2 across both pages", len(assignments))
	}
	if !assignments[1].DirectoryId.IsNull() {
		t.Errorf("platform role directoryId = %#v, want null", assignments[1].DirectoryId)
	}
}

func TestGetUserRoleAssignmentsWithoutFiltersAndEmpty(t *testing.T) {
	t.Parallel()
	service := newTestService(t, func(r *http.Request) *http.Response {
		if got := r.URL.Query().Encode(); got != "limit=100" {
			t.Errorf("query = %q, want only limit", got)
		}
		return jsonResponse(r, http.StatusOK, `{"data":[],"links":{}}`)
	})
	assignments, err := service.GetUserRoleAssignments(context.Background(), "org", "directory", "account", RoleAssignmentFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if assignments == nil || len(assignments) != 0 {
		t.Fatalf("assignments = %#v, want empty and non-nil", assignments)
	}
}

func TestGetGroupRoleAssignmentsFollowsPages(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	service := newTestService(t, func(r *http.Request) *http.Response {
		if r.URL.Path != "/admin/v2/orgs/org/directories/directory/groups/group/role-assignments" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if calls.Add(1) == 1 {
			if got := r.URL.Query()["roleIds"]; !reflect.DeepEqual(got, []string{"atlassian/admin"}) {
				t.Errorf("roleIds = %#v", got)
			}
			return jsonResponse(r, http.StatusOK, `{"data":[{"resourceId":"r1","resourceOwner":"jira","defaultRole":"atlassian/user","roles":["atlassian/admin"]}],"links":{"next":"page-2"}}`)
		}
		return jsonResponse(r, http.StatusOK, `{"data":[{"resourceId":"r2","roles":[]}],"links":{}}`)
	})
	assignments, err := service.GetGroupRoleAssignments(context.Background(), "org", "directory", "group", RoleAssignmentFilter{RoleIDs: []string{"atlassian/admin"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(assignments) != 2 || calls.Load() != 2 {
		t.Fatalf("assignments = %d over %d requests, want 2 over 2", len(assignments), calls.Load())
	}
}

func TestRoleAssignmentListsRejectBadPages(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{name: "repeated cursor", status: http.StatusOK, body: `{"data":[],"links":{"next":"same"}}`, want: `repeated pagination cursor "same"`},
		{name: "error status", status: http.StatusNotFound, body: `{"errors":[{"code":"ADMIN-UAM-404-1"}]}`, want: "ADMIN-UAM-404-1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			service := newTestService(t, func(r *http.Request) *http.Response { return jsonResponse(r, tt.status, tt.body) })
			if _, err := service.GetUserRoleAssignments(context.Background(), "org", "directory", "account", RoleAssignmentFilter{}); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("user: error = %v, want %q", err, tt.want)
			}
			if _, err := service.GetGroupRoleAssignments(context.Background(), "org", "directory", "group", RoleAssignmentFilter{}); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("group: error = %v, want %q", err, tt.want)
			}
		})
	}
}
