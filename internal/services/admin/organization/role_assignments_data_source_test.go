package organization

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func roleAssignmentsTestClient(t *testing.T, wantPath, body string) *client.Client {
	t.Helper()
	httpClient := &http.Client{Transport: userDetailsRoundTripFunc(func(request *http.Request) *http.Response {
		if request.URL.Path != wantPath {
			t.Errorf("path = %q, want %q", request.URL.Path, wantPath)
		}
		if got := request.URL.Query()["resourceIds"]; !reflect.DeepEqual(got, []string{"ari:cloud:confluence::site/1"}) {
			t.Errorf("resourceIds = %#v", got)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    request,
		}
	})}
	atlassianClient, err := client.New(client.Config{AdminAPIKey: "admin-key", HTTPClient: httpClient})
	if err != nil {
		t.Fatal(err)
	}
	return atlassianClient
}

func readRoleAssignments[M any](t *testing.T, ds datasource.DataSource, model M) M {
	t.Helper()
	ctx := context.Background()
	var schemaResponse datasource.SchemaResponse
	ds.Schema(ctx, datasource.SchemaRequest{}, &schemaResponse)
	objectType := schemaResponse.Schema.Type().TerraformType(ctx)
	configState := tfsdk.State{Raw: tftypes.NewValue(objectType, nil), Schema: schemaResponse.Schema}
	if diagnostics := configState.Set(ctx, &model); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	response := datasource.ReadResponse{State: tfsdk.State{Raw: tftypes.NewValue(objectType, nil), Schema: schemaResponse.Schema}}
	ds.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Raw: configState.Raw, Schema: schemaResponse.Schema}}, &response)
	if response.Diagnostics.HasError() {
		t.Fatal(response.Diagnostics)
	}
	var result M
	if diagnostics := response.State.Get(ctx, &result); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	return result
}

func TestUserRoleAssignmentsDataSourceRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	atlassianClient := roleAssignmentsTestClient(t, "/admin/v2/orgs/org/directories/directory/users/account/role-assignments",
		`{"data":[
			{"resourceId":"ari:cloud:confluence::site/1","resourceOwner":"confluence","directoryId":"d1","userDirectoryStatus":"active",
			 "roles":["atlassian/user"],"roleAssignments":[{"role":"atlassian/user","roleAssignmentMethods":["direct","group_direct"]}]},
			{"resourceId":"ari:cloud:platform::org/org","directoryId":null,"roleAssignments":[{"role":"atlassian/org-admin","roleAssignmentMethods":["direct"]}]}
		],"links":{}}`)
	subject := &userRoleAssignmentsDataSource{client: atlassianClient.Organization}
	resourceIDs := types.SetValueMust(types.StringType, []attr.Value{types.StringValue("ari:cloud:confluence::site/1")})
	result := readRoleAssignments(t, subject, userRoleAssignmentsDataSourceModel{
		OrganizationID:  types.StringValue("org"),
		DirectoryID:     types.StringValue("directory"),
		AccountID:       types.StringValue("account"),
		DirectoryIDs:    types.SetNull(types.StringType),
		ResourceOwners:  types.SetNull(types.StringType),
		ResourceIDs:     resourceIDs,
		RoleIDs:         types.SetNull(types.StringType),
		RoleAssignments: types.SetUnknown(types.ObjectType{AttrTypes: userRoleAssignmentAttributeTypes}),
	})
	var assignments []userRoleAssignmentModel
	if diagnostics := result.RoleAssignments.ElementsAs(ctx, &assignments, false); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	if len(assignments) != 2 {
		t.Fatalf("assignments = %d, want 2", len(assignments))
	}
	byResource := map[string]userRoleAssignmentModel{}
	for _, assignment := range assignments {
		byResource[assignment.ResourceID.ValueString()] = assignment
	}
	site := byResource["ari:cloud:confluence::site/1"]
	if site.ResourceOwner.ValueString() != "confluence" || site.DirectoryID.ValueString() != "d1" || site.UserDirectoryStatus.ValueString() != "active" {
		t.Errorf("site assignment = %#v", site)
	}
	var roles []roleAssignmentModel
	if diagnostics := site.RoleAssignments.ElementsAs(ctx, &roles, false); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	var methods []string
	if len(roles) == 1 {
		if diagnostics := roles[0].RoleAssignmentMethods.ElementsAs(ctx, &methods, false); diagnostics.HasError() {
			t.Fatal(diagnostics)
		}
	}
	sort.Strings(methods)
	if len(roles) != 1 || roles[0].Role.ValueString() != "atlassian/user" || !reflect.DeepEqual(methods, []string{"direct", "group_direct"}) {
		t.Errorf("site roles = %#v, methods = %v", roles, methods)
	}
	platform := byResource["ari:cloud:platform::org/org"]
	if !platform.DirectoryID.IsNull() || !platform.UserDirectoryStatus.IsNull() || !platform.ResourceOwner.IsNull() {
		t.Errorf("platform assignment = %#v, want null directory fields", platform)
	}
}

func TestGroupRoleAssignmentsDataSourceRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	atlassianClient := roleAssignmentsTestClient(t, "/admin/v2/orgs/org/directories/directory/groups/group/role-assignments",
		`{"data":[{"resourceId":"ari:cloud:confluence::site/1","resourceOwner":"confluence","defaultRole":"atlassian/user","roles":["atlassian/admin"]},
		          {"resourceId":"ari:cloud:confluence::site/2","defaultRole":null}],"links":{}}`)
	subject := &groupRoleAssignmentsDataSource{client: atlassianClient.Organization}
	result := readRoleAssignments(t, subject, groupRoleAssignmentsDataSourceModel{
		OrganizationID:  types.StringValue("org"),
		DirectoryID:     types.StringValue("directory"),
		GroupID:         types.StringValue("group"),
		DirectoryIDs:    types.SetNull(types.StringType),
		ResourceOwners:  types.SetNull(types.StringType),
		ResourceIDs:     types.SetValueMust(types.StringType, []attr.Value{types.StringValue("ari:cloud:confluence::site/1")}),
		RoleIDs:         types.SetNull(types.StringType),
		RoleAssignments: types.SetUnknown(types.ObjectType{AttrTypes: groupRoleAssignmentAttributeTypes}),
	})
	var assignments []groupRoleAssignmentModel
	if diagnostics := result.RoleAssignments.ElementsAs(ctx, &assignments, false); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	if len(assignments) != 2 {
		t.Fatalf("assignments = %d, want 2", len(assignments))
	}
	byResource := map[string]groupRoleAssignmentModel{}
	for _, assignment := range assignments {
		byResource[assignment.ResourceID.ValueString()] = assignment
	}
	first, second := byResource["ari:cloud:confluence::site/1"], byResource["ari:cloud:confluence::site/2"]
	var roles []string
	if diagnostics := first.Roles.ElementsAs(ctx, &roles, false); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	if first.DefaultRole.ValueString() != "atlassian/user" || !reflect.DeepEqual(roles, []string{"atlassian/admin"}) {
		t.Errorf("first = %#v, roles = %v", first, roles)
	}
	if !second.DefaultRole.IsNull() || second.Roles.IsNull() || len(second.Roles.Elements()) != 0 {
		t.Errorf("second = %#v, want null default_role and empty roles", second)
	}
}
