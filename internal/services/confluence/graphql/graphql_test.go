package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence"
	gqlclient "github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence/graphql"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// fakeGraphQL answers POST /gateway/api/graphql by operation name. Each
// operation has a queue of response bodies; the last one repeats. A body
// "!503" answers with that HTTP status instead. Queries are retried on a 5xx,
// so a status meant to outlast their retries should be last in its queue;
// mutations are sent once.
type fakeGraphQL struct {
	t         *testing.T
	mu        sync.Mutex
	responses map[string][]string
	variables map[string][]map[string]any
}

func newFakeGraphQL(t *testing.T, responses map[string][]string) (*fakeGraphQL, *Service) {
	t.Helper()
	fake := &fakeGraphQL{t: t, responses: responses, variables: map[string][]map[string]any{}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	base, err := confluence.NewForTest(confluence.Config{Mode: confluence.AuthBasic, SiteURL: server.URL, Email: "user@example.com", APIToken: "token"}, server.URL)
	if err != nil {
		t.Fatalf("confluence.NewForTest() error = %v", err)
	}
	return fake, NewService(gqlclient.New(base))
}

func (f *fakeGraphQL) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/_edge/tenant_info" {
		_, _ = w.Write([]byte(`{"cloudId":"cloud-1"}`))
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/gateway/api/graphql" {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
		return
	}
	var body struct {
		OperationName string         `json:"operationName"`
		Query         string         `json:"query"`
		Variables     map[string]any `json:"variables"`
	}
	raw, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(raw, &body); err != nil {
		f.t.Errorf("decode request: %v", err)
	}
	if !strings.Contains(body.Query, " "+body.OperationName) {
		f.t.Errorf("query does not declare operation %s", body.OperationName)
	}
	f.mu.Lock()
	f.variables[body.OperationName] = append(f.variables[body.OperationName], body.Variables)
	queue := f.responses[body.OperationName]
	var next string
	switch len(queue) {
	case 0:
		f.mu.Unlock()
		f.t.Errorf("unexpected operation %s", body.OperationName)
		w.WriteHeader(http.StatusTeapot)
		return
	case 1:
		next = queue[0]
	default:
		next, f.responses[body.OperationName] = queue[0], queue[1:]
	}
	f.mu.Unlock()
	if strings.HasPrefix(next, "!") {
		status, _ := strconv.Atoi(next[1:])
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{}`))
		return
	}
	_, _ = w.Write([]byte(next))
}

func (f *fakeGraphQL) calls(operation string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.variables[operation]
}

func schemas(t *testing.T, subject interface {
	resource.Resource
	resource.ResourceWithIdentity
}) (resource.SchemaResponse, resource.IdentitySchemaResponse) {
	t.Helper()
	ctx := context.Background()
	var schemaResp resource.SchemaResponse
	subject.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	var identityResp resource.IdentitySchemaResponse
	subject.IdentitySchema(ctx, resource.IdentitySchemaRequest{}, &identityResp)
	if schemaResp.Diagnostics.HasError() || identityResp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics = %v %v", schemaResp.Diagnostics, identityResp.Diagnostics)
	}
	return schemaResp, identityResp
}

func stateOf(t *testing.T, schemaResp resource.SchemaResponse, model any) tfsdk.State {
	t.Helper()
	state := emptyState(schemaResp)
	if diags := state.Set(context.Background(), model); diags.HasError() {
		t.Fatalf("state.Set() = %v", diags)
	}
	return state
}

func emptyState(schemaResp resource.SchemaResponse) tfsdk.State {
	return tfsdk.State{Schema: schemaResp.Schema, Raw: tftypes.NewValue(schemaResp.Schema.Type().TerraformType(context.Background()), nil)}
}

func emptyIdentity(identityResp resource.IdentitySchemaResponse) *tfsdk.ResourceIdentity {
	return &tfsdk.ResourceIdentity{Schema: identityResp.IdentitySchema, Raw: tftypes.NewValue(identityResp.IdentitySchema.Type().TerraformType(context.Background()), nil)}
}

const (
	noDefaults    = `{"data":{"defaultSpaceRoleAssignmentsAll":{"nodes":[{"principal":{"__typename":"SpaceRoleAccessClassPrincipal","principalId":"all-product-admins","displayName":"Admins"},"role":{"roleId":"admin"}}],"pageInfo":{"hasNextPage":false}}}}`
	groupDefault  = `{"data":{"defaultSpaceRoleAssignmentsAll":{"nodes":[{"principal":{"__typename":"SpaceRoleAccessClassPrincipal","principalId":"all-product-admins","displayName":"Admins"},"role":{"roleId":"admin"}},{"principal":{"__typename":"SpaceRoleGroupPrincipal","principalId":"g1","displayName":"G1"},"role":{"roleId":"viewer"}}],"pageInfo":{"hasNextPage":false}}}}`
	succeeded     = `{"data":{"%s":{"success":true,"errors":null}}}`
	sitePermsBody = `{"data":{"sitePermissions":{"groups":{"nodes":[%s],"pageInfo":{"hasNextPage":false,"endCursor":"1"}}}}}`
)

func payload(field string) string { return strings.Replace(succeeded, "%s", field, 1) }

func sitePerms(groups ...string) string {
	return strings.Replace(sitePermsBody, "%s", strings.Join(groups, ","), 1)
}

func defaultModel(t *testing.T, roleID string) defaultSpaceRoleAssignmentModel {
	t.Helper()
	principal, diags := types.ObjectValueFrom(context.Background(), principalAttributeTypes(), principalModel{PrincipalType: types.StringValue("GROUP"), PrincipalID: types.StringValue("g1")})
	if diags.HasError() {
		t.Fatalf("principal = %v", diags)
	}
	return defaultSpaceRoleAssignmentModel{ID: types.StringUnknown(), Principal: principal, RoleID: types.StringValue(roleID)}
}

func TestDefaultSpaceRoleAssignmentCreate(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		reads     []string
		set       string
		wantSets  int
		wantErr   bool
		wantState bool
	}{
		"confirmed by a read": {reads: []string{noDefaults, groupDefault}, set: payload("setDefaultSpaceRoleAssignments"), wantSets: 1, wantState: true},
		// The mutation upserts, so an existing default must not be overwritten.
		"existing default is refused": {reads: []string{groupDefault}, wantErr: true},
		"refused payload":             {reads: []string{noDefaults}, set: `{"data":{"setDefaultSpaceRoleAssignments":{"success":false,"errors":[{"message":"Invalid default space role assignment"}]}}}`, wantSets: 1, wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			responses := map[string][]string{"DefaultSpaceRoleAssignments": tt.reads}
			if tt.set != "" {
				responses["SetDefaultSpaceRoleAssignments"] = []string{tt.set}
			}
			fake, service := newFakeGraphQL(t, responses)
			subject := &defaultSpaceRoleAssignmentResource{client: service}
			schemaResp, identityResp := schemas(t, subject)
			plan := stateOf(t, schemaResp, ptr(defaultModel(t, "viewer")))
			resp := &resource.CreateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
			subject.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(plan)}, resp)
			if resp.Diagnostics.HasError() != tt.wantErr || resp.State.Raw.IsNull() == tt.wantState {
				t.Fatalf("diagnostics = %v, state null = %v", resp.Diagnostics, resp.State.Raw.IsNull())
			}
			sets := fake.calls("SetDefaultSpaceRoleAssignments")
			if len(sets) != tt.wantSets {
				t.Fatalf("set calls = %d, want %d", len(sets), tt.wantSets)
			}
			if tt.wantSets == 1 {
				got, _ := json.Marshal(sets[0])
				if string(got) != `{"input":{"spaceRoleAssignmentList":[{"principal":{"principalId":"g1","principalType":"GROUP"},"roleId":"viewer"}]}}` {
					t.Errorf("variables = %s", got)
				}
			}
		})
	}
}

func TestDefaultSpaceRoleAssignmentDeleteConfirmsAbsence(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		read    string
		wantErr bool
	}{
		"gone":          {read: noDefaults},
		"still present": {read: groupDefault, wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			_, service := newFakeGraphQL(t, map[string][]string{
				"DeleteDefaultSpaceRoleAssignments": {payload("deleteDefaultSpaceRoleAssignments")},
				"DefaultSpaceRoleAssignments":       {tt.read},
			})
			subject := &defaultSpaceRoleAssignmentResource{client: service}
			schemaResp, _ := schemas(t, subject)
			model := defaultModel(t, "viewer")
			model.ID = types.StringValue("GROUP,g1")
			state := stateOf(t, schemaResp, &model)
			resp := &resource.DeleteResponse{State: state}
			subject.Delete(ctx, resource.DeleteRequest{State: state}, resp)
			if resp.Diagnostics.HasError() != tt.wantErr {
				t.Fatalf("diagnostics = %v, wantErr %v", resp.Diagnostics, tt.wantErr)
			}
		})
	}
}

func siteGroupModel(t *testing.T, ops ...SiteOperation) sitePermissionGroupModel {
	t.Helper()
	set, diags := operationsSet(context.Background(), ops)
	if diags.HasError() {
		t.Fatalf("operations = %v", diags)
	}
	return sitePermissionGroupModel{GroupID: types.StringValue("g1"), Operations: set}
}

var (
	createSpace  = SiteOperation{Operation: "create", TargetType: "space"}
	personalUse  = SiteOperation{Operation: "use", TargetType: "personalSpace"}
	g1CreateOnly = `{"id":"g1","name":"G1","operations":[{"operation":"create","targetType":"space"}]}`
	g1Personal   = `{"id":"g1","name":"G1","operations":[{"operation":"use","targetType":"personalSpace"}]}`
	otherGroup   = `{"id":"g2","name":"G2","operations":[{"operation":"use","targetType":"personalSpace"}]}`
	siteUpdated  = `{"data":{"updateSitePermission":{"anonymousAccessDSPBlocked":false}}}`
)

func TestSitePermissionGroupCreateRefusesExisting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake, service := newFakeGraphQL(t, map[string][]string{"SitePermissionGroups": {sitePerms(otherGroup, g1Personal)}})
	subject := &sitePermissionGroupResource{client: service}
	schemaResp, identityResp := schemas(t, subject)
	plan := stateOf(t, schemaResp, ptr(siteGroupModel(t, createSpace)))
	resp := &resource.CreateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
	subject.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(plan)}, resp)
	if !resp.Diagnostics.HasError() || len(fake.calls("UpdateSitePermission")) != 0 {
		t.Fatalf("diagnostics = %v, updates = %d; want an error and no update", resp.Diagnostics, len(fake.calls("UpdateSitePermission")))
	}
}

// TestSitePermissionGroupUpdateUsesFreshRead pins that the delta comes from a
// read taken during apply, not from state.
func TestSitePermissionGroupUpdateUsesFreshRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake, service := newFakeGraphQL(t, map[string][]string{
		"SitePermissionGroups": {sitePerms(otherGroup, g1Personal), sitePerms(otherGroup, g1CreateOnly)},
		"UpdateSitePermission": {siteUpdated},
	})
	subject := &sitePermissionGroupResource{client: service}
	schemaResp, identityResp := schemas(t, subject)
	plan := stateOf(t, schemaResp, ptr(siteGroupModel(t, createSpace)))
	// State claims the group already holds what the plan wants; the server
	// says otherwise.
	resp := &resource.UpdateResponse{State: plan, Identity: emptyIdentity(identityResp)}
	subject.Update(ctx, resource.UpdateRequest{Plan: tfsdk.Plan(plan), State: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("diagnostics = %v", resp.Diagnostics)
	}
	updates := fake.calls("UpdateSitePermission")
	if len(updates) != 2 {
		t.Fatalf("updates = %d, want an add and a remove", len(updates))
	}
	add, _ := json.Marshal(updates[0])
	remove, _ := json.Marshal(updates[1])
	if string(add) != `{"input":{"permissionsToAdd":{"groups":[{"id":"g1","operations":[{"operation":"create","targetType":"space"}]}]}}}` ||
		string(remove) != `{"input":{"permissionsToRemove":{"groups":[{"id":"g1","operations":[{"operation":"use","targetType":"personalSpace"}]}]}}}` {
		t.Errorf("updates = %s, %s", add, remove)
	}
}

func TestSitePermissionGroupDelete(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		after   string
		wantErr bool
	}{
		"group leaves the list": {after: sitePerms(otherGroup)},
		"group still listed":    {after: sitePerms(otherGroup, g1Personal), wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			fake, service := newFakeGraphQL(t, map[string][]string{
				"SitePermissionGroups": {sitePerms(otherGroup, g1Personal), tt.after},
				"UpdateSitePermission": {siteUpdated},
			})
			subject := &sitePermissionGroupResource{client: service}
			schemaResp, _ := schemas(t, subject)
			state := stateOf(t, schemaResp, ptr(siteGroupModel(t, createSpace)))
			resp := &resource.DeleteResponse{State: state}
			subject.Delete(ctx, resource.DeleteRequest{State: state}, resp)
			if resp.Diagnostics.HasError() != tt.wantErr {
				t.Fatalf("diagnostics = %v, wantErr %v", resp.Diagnostics, tt.wantErr)
			}
			// What is revoked is what the server says the group holds, not
			// what state recorded.
			removed, _ := json.Marshal(fake.calls("UpdateSitePermission")[0])
			if !strings.Contains(string(removed), `"permissionsToRemove"`) || !strings.Contains(string(removed), `"personalSpace"`) {
				t.Errorf("update = %s", removed)
			}
		})
	}
}

func TestSitePermissionGroupReadRemovesAbsentGroup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, service := newFakeGraphQL(t, map[string][]string{"SitePermissionGroups": {sitePerms(otherGroup)}})
	subject := &sitePermissionGroupResource{client: service}
	schemaResp, identityResp := schemas(t, subject)
	state := stateOf(t, schemaResp, ptr(siteGroupModel(t, personalUse)))
	resp := &resource.ReadResponse{State: state, Identity: emptyIdentity(identityResp)}
	subject.Read(ctx, resource.ReadRequest{State: state}, resp)
	if resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
		t.Fatalf("diagnostics = %v, state null = %v", resp.Diagnostics, resp.State.Raw.IsNull())
	}
}

const sysOps = `{"data":{"confluence_systemOperationRoleConfigurations":[{"systemOperation":"RECOVER_SPACE","description":"Recover","roleId":%s,"defaultRoleId":"admin"}]}}`

func sysOpsWith(roleID string) string { return strings.Replace(sysOps, "%s", roleID, 1) }

func TestSystemOperationRoleConfiguration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake, service := newFakeGraphQL(t, map[string][]string{
		"SetSystemOperationRoleConfiguration": {`{"data":{"confluence_setSystemOperationRoleConfiguration":{"success":true,"errors":[]}}}`},
		"SystemOperationRoleConfigurations":   {sysOpsWith(`null`), sysOpsWith(`"viewer"`), sysOpsWith(`null`)},
	})
	subject := &systemOperationRoleConfigurationResource{client: service}
	schemaResp, identityResp := schemas(t, subject)
	plan := stateOf(t, schemaResp, &systemOperationRoleConfigurationModel{SystemOperation: types.StringValue("RECOVER_SPACE"), RoleID: types.StringValue("viewer"), DefaultRoleID: types.StringUnknown()})
	createResp := &resource.CreateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
	subject.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(plan)}, createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create diagnostics = %v", createResp.Diagnostics)
	}
	deleteResp := &resource.DeleteResponse{State: createResp.State}
	subject.Delete(ctx, resource.DeleteRequest{State: createResp.State}, deleteResp)
	if deleteResp.Diagnostics.HasError() {
		t.Fatalf("delete diagnostics = %v", deleteResp.Diagnostics)
	}
	calls := fake.calls("SetSystemOperationRoleConfiguration")
	set, _ := json.Marshal(calls[0])
	clear, _ := json.Marshal(calls[1])
	if string(set) != `{"cloudId":"cloud-1","input":{"roleId":"viewer","systemOperation":"RECOVER_SPACE"}}` ||
		string(clear) != `{"cloudId":"cloud-1","input":{"roleId":null,"systemOperation":"RECOVER_SPACE"}}` {
		t.Errorf("calls = %s, %s", set, clear)
	}
}

func TestPaginationMustAdvance(t *testing.T) {
	t.Parallel()
	_, service := newFakeGraphQL(t, map[string][]string{
		"SitePermissionGroups": {`{"data":{"sitePermissions":{"groups":{"nodes":[],"pageInfo":{"hasNextPage":true,"endCursor":"1"}}}}}`},
	})
	if _, err := service.GetSitePermissionGroups(context.Background()); err == nil || !strings.Contains(err.Error(), "did not advance") {
		t.Fatalf("error = %v, want a pagination error", err)
	}
}

func TestErrorClassification(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		status        int
		body          string
		wantAmbiguous bool
	}{
		// Only rejected input was observed as top-level errors; the gateway
		// may report a downstream failure the same way.
		"top-level errors do not settle it": {status: http.StatusOK, body: `{"errors":[{"message":"Operation not supported"}]}`, wantAmbiguous: true},
		"a refused payload is an answer":    {status: http.StatusOK, body: `{"data":{"deleteDefaultSpaceRoleAssignments":{"success":false,"errors":[{"message":"no"}]}}}`},
		"a 400 is an answer":                {status: http.StatusBadRequest, body: `{"message":"bad"}`},
		"a 503 may have been applied":       {status: http.StatusServiceUnavailable, body: `{}`, wantAmbiguous: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(server.Close)
			base, err := confluence.NewForTest(confluence.Config{Mode: confluence.AuthBasic, SiteURL: server.URL, Email: "user@example.com", APIToken: "token"}, server.URL)
			if err != nil {
				t.Fatal(err)
			}
			err = NewService(gqlclient.New(base)).DeleteDefaultSpaceRoleAssignment(context.Background(), Principal{Type: "GROUP", ID: "g1"})
			if err == nil {
				t.Fatal("want an error")
			}
			if got := gqlclient.OutcomeMayBeAmbiguous(err); got != tt.wantAmbiguous {
				t.Errorf("OutcomeMayBeAmbiguous(%v) = %v, want %v", err, got, tt.wantAmbiguous)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

func TestDefaultSpaceRoleAssignmentCreateUnsettled(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		set       string
		reads     []string
		wantErr   bool
		wantState bool
		wantRole  string
	}{
		"5xx but the read confirms": {set: "!503", reads: []string{noDefaults, groupDefault}, wantState: true, wantRole: "viewer"},
		// Nothing confirms the outcome, so the principal is recorded without
		// a role instead of being left outside state.
		"5xx and the read fails":                      {set: "!503", reads: []string{noDefaults, "!503"}, wantErr: true, wantState: true},
		"top-level errors and the read shows nothing": {set: `{"errors":[{"message":"downstream timeout"}]}`, reads: []string{noDefaults}, wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			_, service := newFakeGraphQL(t, map[string][]string{
				"DefaultSpaceRoleAssignments":    tt.reads,
				"SetDefaultSpaceRoleAssignments": {tt.set},
			})
			subject := &defaultSpaceRoleAssignmentResource{client: service}
			schemaResp, identityResp := schemas(t, subject)
			plan := stateOf(t, schemaResp, ptr(defaultModel(t, "viewer")))
			resp := &resource.CreateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
			subject.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(plan)}, resp)
			if resp.Diagnostics.HasError() != tt.wantErr || resp.State.Raw.IsNull() == tt.wantState {
				t.Fatalf("diagnostics = %v, state null = %v", resp.Diagnostics, resp.State.Raw.IsNull())
			}
			if !tt.wantState {
				return
			}
			var got defaultSpaceRoleAssignmentModel
			resp.Diagnostics.Append(resp.State.Get(ctx, &got)...)
			// Terraform rejects unknown values in an apply result.
			if !resp.State.Raw.IsFullyKnown() {
				t.Errorf("state holds unknown values: %v", resp.State.Raw)
			}
			if got.ID.ValueString() != "GROUP,g1" || got.RoleID.ValueString() != tt.wantRole || got.RoleID.IsNull() != (tt.wantRole == "") {
				t.Errorf("state = %v %v, want GROUP,g1 role %q", got.ID, got.RoleID, tt.wantRole)
			}
		})
	}
}

func TestSitePermissionGroupApplyUnsettled(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		add         string
		final       string
		wantErr     bool
		wantRemoves int
	}{
		// The add timed out but was applied: the removal still runs and the
		// read settles it.
		"5xx add, read matches": {add: "!503", final: sitePerms(otherGroup, g1CreateOnly), wantRemoves: 1},
		// The server refused the add, so nothing more is sent.
		"refused add": {add: "!400", final: sitePerms(otherGroup, g1Personal), wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			fake, service := newFakeGraphQL(t, map[string][]string{
				"SitePermissionGroups": {sitePerms(otherGroup, g1Personal), tt.final},
				"UpdateSitePermission": {tt.add, siteUpdated},
			})
			subject := &sitePermissionGroupResource{client: service}
			schemaResp, identityResp := schemas(t, subject)
			plan := stateOf(t, schemaResp, ptr(siteGroupModel(t, createSpace)))
			resp := &resource.UpdateResponse{State: plan, Identity: emptyIdentity(identityResp)}
			subject.Update(ctx, resource.UpdateRequest{Plan: tfsdk.Plan(plan), State: plan}, resp)
			if resp.Diagnostics.HasError() != tt.wantErr {
				t.Fatalf("diagnostics = %v, wantErr %v", resp.Diagnostics, tt.wantErr)
			}
			removes := 0
			for _, call := range fake.calls("UpdateSitePermission") {
				if _, ok := call["input"].(map[string]any)["permissionsToRemove"]; ok {
					removes++
				}
			}
			if removes != tt.wantRemoves {
				t.Errorf("removals = %d, want %d", removes, tt.wantRemoves)
			}
			// Each mutation is sent once: a retry would hide the 5xx behind
			// the next queued success.
			if calls := len(fake.calls("UpdateSitePermission")); calls != 1+tt.wantRemoves {
				t.Errorf("UpdateSitePermission calls = %d, want %d", calls, 1+tt.wantRemoves)
			}
			// State holds what the server reported, not the plan.
			var got sitePermissionGroupModel
			resp.Diagnostics.Append(resp.State.Get(ctx, &got)...)
			ops, _ := operationsFromSet(ctx, got.Operations)
			want := []SiteOperation{createSpace}
			if tt.wantErr {
				want = []SiteOperation{personalUse}
			}
			if !sameOperations(ops, want) {
				t.Errorf("state operations = %v, want %v", ops, want)
			}
		})
	}
}

func TestSystemOperationRoleConfigurationCreateRefusesOverride(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake, service := newFakeGraphQL(t, map[string][]string{"SystemOperationRoleConfigurations": {sysOpsWith(`"admin"`)}})
	subject := &systemOperationRoleConfigurationResource{client: service}
	schemaResp, identityResp := schemas(t, subject)
	plan := stateOf(t, schemaResp, &systemOperationRoleConfigurationModel{SystemOperation: types.StringValue("RECOVER_SPACE"), RoleID: types.StringValue("admin"), DefaultRoleID: types.StringUnknown()})
	resp := &resource.CreateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
	subject.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(plan)}, resp)
	if !resp.Diagnostics.HasError() || len(fake.calls("SetSystemOperationRoleConfiguration")) != 0 {
		t.Fatalf("diagnostics = %v; want a refusal without a write", resp.Diagnostics)
	}
}

func TestImportValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tests := map[string]struct {
		subject interface {
			resource.Resource
			resource.ResourceWithIdentity
			resource.ResourceWithImportState
		}
		id string
	}{
		"default role without a principal id": {subject: &defaultSpaceRoleAssignmentResource{}, id: "GROUP"},
		"default role for a guest":            {subject: &defaultSpaceRoleAssignmentResource{}, id: "GUEST,a1"},
		"default role with a blank id":        {subject: &defaultSpaceRoleAssignmentResource{}, id: "GROUP, "},
		"site permission with a blank group":  {subject: &sitePermissionGroupResource{}, id: " "},
		"excluded system operation":           {subject: &systemOperationRoleConfigurationResource{}, id: "FALLBACK_ROLE"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			schemaResp, identityResp := schemas(t, tt.subject)
			resp := &resource.ImportStateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
			tt.subject.ImportState(ctx, resource.ImportStateRequest{ID: tt.id}, resp)
			if !resp.Diagnostics.HasError() {
				t.Fatalf("import %q succeeded, want a validation error", tt.id)
			}
		})
	}
}

func TestImportByIdentity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	subject := &systemOperationRoleConfigurationResource{}
	schemaResp, identityResp := schemas(t, subject)
	identity := emptyIdentity(identityResp)
	if diags := identity.Set(ctx, &systemOperationIdentity{SystemOperation: types.StringValue(" SPACE_OWNER ")}); diags.HasError() {
		t.Fatal(diags)
	}
	resp := &resource.ImportStateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
	subject.ImportState(ctx, resource.ImportStateRequest{Identity: identity}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("diagnostics = %v", resp.Diagnostics)
	}
	var got systemOperationIdentity
	resp.Diagnostics.Append(resp.Identity.Get(ctx, &got)...)
	if got.SystemOperation.ValueString() != "SPACE_OWNER" {
		t.Errorf("identity = %q, want SPACE_OWNER", got.SystemOperation.ValueString())
	}
}

func TestPaginationFollowsCursor(t *testing.T) {
	t.Parallel()
	fake, service := newFakeGraphQL(t, map[string][]string{
		"SitePermissionGroups": {
			`{"data":{"sitePermissions":{"groups":{"nodes":[` + g1Personal + `],"pageInfo":{"hasNextPage":true,"endCursor":"1"}}}}}`,
			`{"data":{"sitePermissions":{"groups":{"nodes":[` + otherGroup + `],"pageInfo":{"hasNextPage":false,"endCursor":"2"}}}}}`,
		},
	})
	groups, err := service.GetSitePermissionGroups(context.Background())
	if err != nil || len(groups) != 2 {
		t.Fatalf("groups = %v, err = %v; want both pages", groups, err)
	}
	if calls := fake.calls("SitePermissionGroups"); len(calls) != 2 || calls[1]["after"] != "1" {
		t.Errorf("calls = %v, want the second to start after cursor 1", calls)
	}
}

func TestNotSentIsSettled(t *testing.T) {
	t.Parallel()
	if gqlclient.OutcomeMayBeAmbiguous(fmt.Errorf("op: %w", gqlclient.ErrNotSent)) {
		t.Error("a request that was never sent must not be ambiguous")
	}
}

func TestUnsupportedAuthIsRefusedBeforeSending(t *testing.T) {
	t.Parallel()
	tests := map[string]func(siteURL string) confluence.Config{
		// site_url points at the test server, so cloud id discovery would be
		// seen there too.
		"scoped API token": func(siteURL string) confluence.Config {
			return confluence.Config{Mode: confluence.AuthBasicScopedAPIToken, SiteURL: siteURL, Email: "user@example.com", APIToken: "token"}
		},
		"service account API key": func(siteURL string) confluence.Config {
			return confluence.Config{Mode: confluence.AuthServiceAccountAPIToken, SiteURL: siteURL, ServiceAccountAPIToken: "token"}
		},
	}
	calls := map[string]func(context.Context, *Service) error{
		"read site permissions": func(ctx context.Context, s *Service) error {
			_, err := s.GetSitePermissionGroups(ctx)
			return err
		},
		"read system operations": func(ctx context.Context, s *Service) error {
			_, err := s.GetSystemOperationRoleConfigurations(ctx)
			return err
		},
		"add site permission": func(ctx context.Context, s *Service) error {
			return s.AddSitePermissionGroupOperations(ctx, "g1", []SiteOperation{createSpace})
		},
		"set system operation": func(ctx context.Context, s *Service) error {
			return s.SetSystemOperationRoleConfiguration(ctx, "SPACE_OWNER", ptr("admin"))
		},
	}
	for name, config := range tests {
		for callName, call := range calls {
			t.Run(name+"/"+callName, func(t *testing.T) {
				t.Parallel()
				server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}))
				t.Cleanup(server.Close)
				base, err := confluence.NewForTest(config(server.URL), server.URL)
				if err != nil {
					t.Fatalf("confluence.NewForTest() error = %v", err)
				}
				err = call(context.Background(), NewService(gqlclient.New(base)))
				if !errors.Is(err, gqlclient.ErrUnsupportedAuth) || gqlclient.OutcomeMayBeAmbiguous(err) {
					t.Errorf("error = %v, want a settled ErrUnsupportedAuth", err)
				}
			})
		}
	}
}
