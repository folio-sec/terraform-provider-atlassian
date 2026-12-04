package space

import (
	"context"
	"net/http"
	"testing"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

type captureSetter struct {
	calls int
	value any
}

func (c *captureSetter) Set(_ context.Context, value any) diag.Diagnostics {
	c.calls++
	c.value = value
	return nil
}

func assignmentsSet(t *testing.T, roles map[Principal]string) types.Set {
	t.Helper()
	var rows []SpaceRoleAssignment
	for _, principal := range sortedPrincipals(roles) {
		rows = append(rows, SpaceRoleAssignment{Principal: principal, RoleID: roles[principal]})
	}
	value, diags := assignmentsValue(context.Background(), rows)
	if diags.HasError() {
		t.Fatalf("assignmentsValue() = %v", diags)
	}
	return value
}

func TestRoleAssignmentsApplyStateWriting(t *testing.T) {
	t.Parallel()
	desired := map[Principal]string{ownerPrincipal: "editor"}
	tests := map[string]struct {
		fake      *fakeRoleAssignmentsService
		wantState bool
		wantErr   bool
		wantLen   int
	}{
		"definite refusal before any change writes no state": {
			fake:    &fakeRoleAssignmentsService{current: map[Principal]string{ownerPrincipal: "admin"}, failOn: map[string]error{"set owner=editor": definiteRefusal}},
			wantErr: true,
		},
		"no change writes the plan": {
			fake:      &fakeRoleAssignmentsService{current: map[Principal]string{ownerPrincipal: "editor"}},
			wantState: true, wantLen: 1,
		},
		"an empty read-back is written, not the plan": {
			fake: &fakeRoleAssignmentsService{
				current: map[Principal]string{},
				ignored: map[Principal]bool{ownerPrincipal: true},
			},
			wantState: true, wantErr: true, wantLen: 0,
		},
		"partial failure writes the observed set": {
			fake: &fakeRoleAssignmentsService{
				current: map[Principal]string{ownerPrincipal: "admin", otherPrincipal: "admin"},
				failOn:  map[string]error{"remove other": definiteRefusal},
			},
			wantState: true, wantErr: true, wantLen: 2,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			resource := &roleAssignmentsResource{client: tt.fake}
			state, identity := &captureSetter{}, &captureSetter{}
			var diagnostics diag.Diagnostics
			plan := roleAssignmentsState{SpaceID: types.StringValue("1"), Assignments: assignmentsSet(t, desired)}

			resource.apply(ctx, plan, state, identity, &diagnostics, "create")
			if diagnostics.HasError() != tt.wantErr {
				t.Fatalf("diagnostics = %v, wantErr %v", diagnostics, tt.wantErr)
			}
			if (state.calls > 0) != tt.wantState || (identity.calls > 0) != tt.wantState {
				t.Fatalf("state calls = %d, identity calls = %d, want written = %v", state.calls, identity.calls, tt.wantState)
			}
			if !tt.wantState {
				return
			}
			written, ok := state.value.(*roleAssignmentsState)
			if !ok {
				t.Fatalf("state value = %T, want *roleAssignmentsState", state.value)
			}
			if got := len(written.Assignments.Elements()); got != tt.wantLen || written.ID.ValueString() != "1" {
				t.Errorf("written id = %q with %d assignments, want id 1 with %d", written.ID.ValueString(), got, tt.wantLen)
			}
		})
	}
}

func roleAssignmentsSchemas(t *testing.T) (resource.SchemaResponse, resource.IdentitySchemaResponse) {
	t.Helper()
	ctx := context.Background()
	subject := &roleAssignmentsResource{}
	var schemaResp resource.SchemaResponse
	subject.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	var identityResp resource.IdentitySchemaResponse
	subject.IdentitySchema(ctx, resource.IdentitySchemaRequest{}, &identityResp)
	if schemaResp.Diagnostics.HasError() || identityResp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics = %v %v", schemaResp.Diagnostics, identityResp.Diagnostics)
	}
	return schemaResp, identityResp
}

func TestRoleAssignmentsReadNotFound(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		err         error
		wantRemoved bool
	}{
		"confluence 404 removes with a warning": {err: &confluence.HTTPError{StatusCode: http.StatusNotFound}, wantRemoved: true},
		"gateway 404 is an error":               {err: &confluence.HTTPError{StatusCode: http.StatusNotFound, GatewayRouting: true}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			schemaResp, identityResp := roleAssignmentsSchemas(t)
			state := tfsdk.State{Schema: schemaResp.Schema, Raw: tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil)}
			if diags := state.Set(ctx, &roleAssignmentsState{
				ID: types.StringValue("1"), SpaceID: types.StringValue("1"),
				Assignments: assignmentsSet(t, map[Principal]string{ownerPrincipal: "admin"}),
			}); diags.HasError() {
				t.Fatalf("state.Set() = %v", diags)
			}
			identityType := identityResp.IdentitySchema.Type().TerraformType(ctx)
			resp := &resource.ReadResponse{
				State:    state,
				Identity: &tfsdk.ResourceIdentity{Schema: identityResp.IdentitySchema, Raw: tftypes.NewValue(identityType, nil)},
			}
			fake := &fakeRoleAssignmentsService{current: map[Principal]string{}, readErrOn: map[int]error{1: tt.err}}
			(&roleAssignmentsResource{client: fake}).Read(ctx, resource.ReadRequest{State: state}, resp)

			if removed := resp.State.Raw.IsNull(); removed != tt.wantRemoved {
				t.Fatalf("removed = %v, want %v (diagnostics %v)", removed, tt.wantRemoved, resp.Diagnostics)
			}
			if tt.wantRemoved && (resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 1) {
				t.Errorf("diagnostics = %v, want exactly one warning", resp.Diagnostics)
			}
			if !tt.wantRemoved && !resp.Diagnostics.HasError() {
				t.Errorf("diagnostics = %v, want an error", resp.Diagnostics)
			}
		})
	}
}

func TestRoleAssignmentsImportState(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		id         string
		identityID string
		wantErr    bool
	}{
		"numeric string id":       {id: " 229378 "},
		"identity":                {identityID: "229378"},
		"non-numeric id":          {id: "~owner", wantErr: true},
		"non-numeric identity":    {identityID: "KEY", wantErr: true},
		"neither id nor identity": {wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			schemaResp, identityResp := roleAssignmentsSchemas(t)
			identityType := identityResp.IdentitySchema.Type().TerraformType(ctx)
			req := resource.ImportStateRequest{ID: tt.id}
			if tt.identityID != "" {
				identity := &tfsdk.ResourceIdentity{Schema: identityResp.IdentitySchema, Raw: tftypes.NewValue(identityType, nil)}
				if diags := identity.Set(ctx, &roleAssignmentsIdentity{SpaceID: types.StringValue(tt.identityID)}); diags.HasError() {
					t.Fatalf("identity.Set() = %v", diags)
				}
				req.Identity = identity
			}
			resp := &resource.ImportStateResponse{
				State:    tfsdk.State{Schema: schemaResp.Schema, Raw: tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil)},
				Identity: &tfsdk.ResourceIdentity{Schema: identityResp.IdentitySchema, Raw: tftypes.NewValue(identityType, nil)},
			}
			(&roleAssignmentsResource{}).ImportState(ctx, req, resp)
			if resp.Diagnostics.HasError() != tt.wantErr {
				t.Fatalf("diagnostics = %v, wantErr %v", resp.Diagnostics, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			var spaceID types.String
			resp.Diagnostics.Append(resp.State.GetAttribute(ctx, path.Root("space_id"), &spaceID)...)
			if spaceID.ValueString() != "229378" {
				t.Errorf("space_id = %q, want 229378", spaceID.ValueString())
			}
		})
	}
}

func TestDesiredAssignmentsUnknownElement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	elementType := types.ObjectType{AttrTypes: roleAssignmentAttributeTypes()}
	known := assignmentsSet(t, map[Principal]string{ownerPrincipal: "admin"}).Elements()[0]
	set, diags := types.SetValue(elementType, []attr.Value{known, types.ObjectUnknown(roleAssignmentAttributeTypes())})
	if diags.HasError() {
		t.Fatalf("SetValue() = %v", diags)
	}
	desired, diags := desiredAssignments(ctx, set, true)
	if diags.HasError() || len(desired) != 1 {
		t.Fatalf("desiredAssignments(skipUnknown) = %v, %v; want the known element and no error", desired, diags)
	}
	if _, diags := desiredAssignments(ctx, set, false); !diags.HasError() {
		t.Fatal("desiredAssignments() reported no error for an unknown element during apply")
	}
}
