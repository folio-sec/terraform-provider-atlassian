package space

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// routeServer answers each "METHOD path" with the next queued response and
// records every request body it received.
type routeServer struct {
	t *testing.T

	mu        sync.Mutex
	responses map[string][]routeResponse
	requests  map[string][]string
}

type routeResponse struct {
	status int
	body   string
}

func newRouteServer(t *testing.T, responses map[string][]routeResponse) (*routeServer, *httptest.Server) {
	t.Helper()
	fake := &routeServer{t: t, responses: responses, requests: map[string][]string{}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return fake, server
}

func (f *routeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Errorf("read request body: %v", err)
	}
	route := r.Method + " " + r.URL.Path
	f.mu.Lock()
	f.requests[route] = append(f.requests[route], string(body))
	queue := f.responses[route]
	var next routeResponse
	switch len(queue) {
	case 0:
		f.mu.Unlock()
		f.t.Errorf("unexpected request %s", route)
		w.WriteHeader(http.StatusTeapot)
		return
	case 1:
		next = queue[0]
	default:
		next, f.responses[route] = queue[0], queue[1:]
	}
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(next.status)
	_, _ = w.Write([]byte(next.body))
}

func (f *routeServer) bodies(route string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests[route]...)
}

func resourceSchemas(t *testing.T, subject interface {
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
	ctx := context.Background()
	state := tfsdk.State{Schema: schemaResp.Schema, Raw: tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil)}
	if diags := state.Set(ctx, model); diags.HasError() {
		t.Fatalf("state.Set() = %v", diags)
	}
	return state
}

func emptyState(schemaResp resource.SchemaResponse) tfsdk.State {
	ctx := context.Background()
	return tfsdk.State{Schema: schemaResp.Schema, Raw: tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil)}
}

func emptyIdentity(identityResp resource.IdentitySchemaResponse) *tfsdk.ResourceIdentity {
	ctx := context.Background()
	return &tfsdk.ResourceIdentity{Schema: identityResp.IdentitySchema, Raw: tftypes.NewValue(identityResp.IdentitySchema.Type().TerraformType(ctx), nil)}
}

func jsonEqual(t *testing.T, got, want string) bool {
	t.Helper()
	var gotValue, wantValue any
	if err := json.Unmarshal([]byte(got), &gotValue); err != nil {
		t.Fatalf("unmarshal %q: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatalf("unmarshal %q: %v", want, err)
	}
	gotJSON, _ := json.Marshal(gotValue)
	wantJSON, _ := json.Marshal(wantValue)
	return string(gotJSON) == string(wantJSON)
}

const settingsRoute = "/wiki/rest/api/space/~owner/settings"

func TestSpaceSettingsCreate(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		plan       spaceSettingsResourceModel
		readBodies []routeResponse
		wantSent   string
		wantErr    bool
	}{
		"unconfigured settings are sent with their current values": {
			plan: spaceSettingsResourceModel{SpaceKey: types.StringValue("~owner"), RouteOverrideEnabled: types.BoolUnknown(), ContentMode: types.StringValue("compact")},
			readBodies: []routeResponse{
				{status: http.StatusOK, body: `{"routeOverrideEnabled":true,"_links":{}}`},
				{status: http.StatusOK, body: `{"routeOverrideEnabled":true,"contentMode":"compact","_links":{}}`},
			},
			wantSent: `{"routeOverrideEnabled":true,"contentMode":"compact"}`,
		},
		"a current content mode is kept": {
			plan: spaceSettingsResourceModel{SpaceKey: types.StringValue("~owner"), RouteOverrideEnabled: types.BoolValue(false), ContentMode: types.StringUnknown()},
			readBodies: []routeResponse{
				{status: http.StatusOK, body: `{"routeOverrideEnabled":true,"contentMode":"compact","_links":{}}`},
				{status: http.StatusOK, body: `{"routeOverrideEnabled":false,"contentMode":"compact","_links":{}}`},
			},
			wantSent: `{"routeOverrideEnabled":false,"contentMode":"compact"}`,
		},
		"a read that disagrees is an error": {
			plan: spaceSettingsResourceModel{SpaceKey: types.StringValue("~owner"), RouteOverrideEnabled: types.BoolUnknown(), ContentMode: types.StringValue("compact")},
			readBodies: []routeResponse{
				{status: http.StatusOK, body: `{"routeOverrideEnabled":true,"_links":{}}`},
				{status: http.StatusOK, body: `{"routeOverrideEnabled":true,"_links":{}}`},
			},
			wantSent: `{"routeOverrideEnabled":true,"contentMode":"compact"}`,
			wantErr:  true,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			fake, server := newRouteServer(t, map[string][]routeResponse{
				"PUT " + settingsRoute: {{status: http.StatusOK, body: `{"routeOverrideEnabled":true,"_links":{}}`}},
				"GET " + settingsRoute: tt.readBodies,
			})
			subject := &spaceSettingsResource{client: NewService(newTestClient(t, server))}
			schemaResp, identityResp := resourceSchemas(t, subject)
			plan := stateOf(t, schemaResp, &tt.plan)
			resp := &resource.CreateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
			config := stateOf(t, schemaResp, &spaceSettingsResourceModel{SpaceKey: tt.plan.SpaceKey, RouteOverrideEnabled: configured(tt.plan.RouteOverrideEnabled), ContentMode: configuredString(tt.plan.ContentMode)})
			subject.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(plan), Config: tfsdk.Config(config)}, resp)

			if resp.Diagnostics.HasError() != tt.wantErr {
				t.Fatalf("diagnostics = %v, wantErr %v", resp.Diagnostics, tt.wantErr)
			}
			sent := fake.bodies("PUT " + settingsRoute)
			if len(sent) != 1 || !jsonEqual(t, sent[0], tt.wantSent) {
				t.Fatalf("PUT bodies = %q, want %s", sent, tt.wantSent)
			}
			if tt.wantErr != resp.State.Raw.IsNull() {
				t.Errorf("state null = %v, want %v", resp.State.Raw.IsNull(), tt.wantErr)
			}
		})
	}
}

// configured returns the configuration a test plan stands for: values
// unknown in the plan were left out of the configuration.
func configured(value types.Bool) types.Bool {
	if value.IsUnknown() {
		return types.BoolNull()
	}
	return value
}

func configuredString(value types.String) types.String {
	if value.IsUnknown() {
		return types.StringNull()
	}
	return value
}

func TestSpaceSettingsUpdateStopsWhenAnOmittedSettingChanged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake, server := newRouteServer(t, map[string][]routeResponse{
		"GET " + settingsRoute: {{status: http.StatusOK, body: `{"routeOverrideEnabled":false,"contentMode":"standard","_links":{}}`}},
	})
	subject := &spaceSettingsResource{client: NewService(newTestClient(t, server))}
	schemaResp, identityResp := resourceSchemas(t, subject)
	// route_override_enabled is omitted, so its planned true came from state.
	plan := stateOf(t, schemaResp, &spaceSettingsResourceModel{SpaceKey: types.StringValue("~owner"), RouteOverrideEnabled: types.BoolValue(true), ContentMode: types.StringValue("compact")})
	config := stateOf(t, schemaResp, &spaceSettingsResourceModel{SpaceKey: types.StringValue("~owner"), RouteOverrideEnabled: types.BoolNull(), ContentMode: types.StringValue("compact")})
	resp := &resource.UpdateResponse{State: plan, Identity: emptyIdentity(identityResp)}
	subject.Update(ctx, resource.UpdateRequest{Plan: tfsdk.Plan(plan), Config: tfsdk.Config(config), State: plan}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("want an error for a setting changed since the plan")
	}
	if sent := fake.bodies("PUT " + settingsRoute); len(sent) != 0 {
		t.Errorf("PUT bodies = %q, want none", sent)
	}
}

func TestSpaceSettingsReadNotFoundRemoves(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, server := newRouteServer(t, map[string][]routeResponse{
		"GET " + settingsRoute: {{status: http.StatusNotFound, body: `{"statusCode":404,"message":"No space with key"}`}},
	})
	subject := &spaceSettingsResource{client: NewService(newTestClient(t, server))}
	schemaResp, identityResp := resourceSchemas(t, subject)
	state := stateOf(t, schemaResp, &spaceSettingsResourceModel{SpaceKey: types.StringValue("~owner"), RouteOverrideEnabled: types.BoolValue(true), ContentMode: types.StringValue("compact")})
	resp := &resource.ReadResponse{State: state, Identity: emptyIdentity(identityResp)}
	subject.Read(ctx, resource.ReadRequest{State: state}, resp)
	if resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
		t.Fatalf("diagnostics = %v, state null = %v; want removed", resp.Diagnostics, resp.State.Raw.IsNull())
	}
}

func TestSpacePropertyReadNotFoundThenFound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, server := newRouteServer(t, map[string][]routeResponse{
		"GET " + propertyRoute: {
			{status: http.StatusNotFound, body: `{"errors":[{"status":404,"code":"NOT_FOUND","title":"Not Found"}]}`},
			{status: http.StatusOK, body: propertyBody(`2`, 3)},
		},
		"GET " + spaceRoute: {{status: http.StatusOK, body: spaceBody}},
	})
	subject := &spacePropertyResource{client: NewService(newTestClient(t, server))}
	schemaResp, identityResp := resourceSchemas(t, subject)
	state := stateOf(t, schemaResp, &spacePropertyResourceModel{
		SpaceID: types.StringValue("229378"), ID: types.StringValue("77"), Key: types.StringValue("settings"),
		Value: jsontypes.NewNormalizedValue(`1`), VersionNumber: types.Int64Value(1),
	})
	resp := &resource.ReadResponse{State: state, Identity: emptyIdentity(identityResp)}
	subject.Read(ctx, resource.ReadRequest{State: state}, resp)
	if resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
		t.Fatalf("diagnostics = %v, state null = %v; want the property kept", resp.Diagnostics, resp.State.Raw.IsNull())
	}
	var got spacePropertyResourceModel
	resp.Diagnostics.Append(resp.State.Get(ctx, &got)...)
	if got.Value.ValueString() != "2" || got.VersionNumber.ValueInt64() != 3 {
		t.Errorf("state = %s v%d, want 2 v3", got.Value.ValueString(), got.VersionNumber.ValueInt64())
	}
}

const (
	propertiesRoute = "/wiki/api/v2/spaces/229378/properties"
	propertyRoute   = propertiesRoute + "/77"
	spaceRoute      = "/wiki/api/v2/spaces/229378"
	spaceBody       = `{"id":"229378","key":"~owner","name":"Owner","type":"personal","status":"current","authorId":"a"}`
)

func propertyBody(value string, version int) string {
	return `{"id":"77","key":"settings","value":` + value + `,"version":{"number":` + strconv.Itoa(version) + `}}`
}

func TestSpacePropertyCreateSendsDecodedValue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake, server := newRouteServer(t, map[string][]routeResponse{
		"POST " + propertiesRoute: {{status: http.StatusCreated, body: propertyBody(`{"a":1}`, 1)}},
	})
	subject := &spacePropertyResource{client: NewService(newTestClient(t, server))}
	schemaResp, identityResp := resourceSchemas(t, subject)
	plan := stateOf(t, schemaResp, &spacePropertyResourceModel{
		SpaceID: types.StringValue("229378"), ID: types.StringUnknown(), Key: types.StringValue("settings"),
		Value: jsontypes.NewNormalizedValue(`{ "a": 1 }`), VersionNumber: types.Int64Unknown(),
	})
	resp := &resource.CreateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
	subject.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(plan)}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("diagnostics = %v", resp.Diagnostics)
	}
	sent := fake.bodies("POST " + propertiesRoute)
	if len(sent) != 1 || !jsonEqual(t, sent[0], `{"key":"settings","value":{"a":1}}`) {
		t.Fatalf("POST bodies = %q", sent)
	}
	var got spacePropertyResourceModel
	resp.Diagnostics.Append(resp.State.Get(ctx, &got)...)
	if got.ID.ValueString() != "77" || got.VersionNumber.ValueInt64() != 1 {
		t.Errorf("state = %+v", got)
	}
}

func TestSpacePropertyCreateAmbiguousWritesNoState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake, server := newRouteServer(t, map[string][]routeResponse{
		"POST " + propertiesRoute: {{status: http.StatusBadGateway, body: `{}`}},
	})
	subject := &spacePropertyResource{client: NewService(newTestClient(t, server))}
	schemaResp, identityResp := resourceSchemas(t, subject)
	plan := stateOf(t, schemaResp, &spacePropertyResourceModel{
		SpaceID: types.StringValue("229378"), ID: types.StringUnknown(), Key: types.StringValue("settings"),
		Value: jsontypes.NewNormalizedValue(`true`), VersionNumber: types.Int64Unknown(),
	})
	resp := &resource.CreateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
	subject.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(plan)}, resp)
	if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
		t.Fatalf("diagnostics = %v, state null = %v; want an error and no state", resp.Diagnostics, resp.State.Raw.IsNull())
	}
	if got := len(fake.bodies("POST " + propertiesRoute)); got != 1 {
		t.Errorf("POST sent %d times, want once", got)
	}
}

func TestSpacePropertyUpdateUsesFreshVersion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fake, server := newRouteServer(t, map[string][]routeResponse{
		"GET " + propertyRoute: {{status: http.StatusOK, body: propertyBody(`1`, 4)}, {status: http.StatusOK, body: propertyBody(`2`, 5)}},
		"PUT " + propertyRoute: {{status: http.StatusOK, body: propertyBody(`2`, 5)}},
	})
	subject := &spacePropertyResource{client: NewService(newTestClient(t, server))}
	schemaResp, identityResp := resourceSchemas(t, subject)
	prior := stateOf(t, schemaResp, &spacePropertyResourceModel{
		SpaceID: types.StringValue("229378"), ID: types.StringValue("77"), Key: types.StringValue("settings"),
		Value: jsontypes.NewNormalizedValue(`1`), VersionNumber: types.Int64Value(2),
	})
	plan := stateOf(t, schemaResp, &spacePropertyResourceModel{
		SpaceID: types.StringValue("229378"), ID: types.StringValue("77"), Key: types.StringValue("settings"),
		Value: jsontypes.NewNormalizedValue(`2`), VersionNumber: types.Int64Unknown(),
	})
	resp := &resource.UpdateResponse{State: prior, Identity: emptyIdentity(identityResp)}
	subject.Update(ctx, resource.UpdateRequest{Plan: tfsdk.Plan(plan), State: prior}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("diagnostics = %v", resp.Diagnostics)
	}
	sent := fake.bodies("PUT " + propertyRoute)
	if len(sent) != 1 || !jsonEqual(t, sent[0], `{"key":"settings","value":2,"version":{"number":5}}`) {
		t.Fatalf("PUT bodies = %q, want version 5 from the fresh read", sent)
	}
}

func TestSpacePropertyReadNotFound(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		spaceStatus int
		wantRemoved bool
	}{
		"readable space means the property is gone": {spaceStatus: http.StatusOK, wantRemoved: true},
		"unreadable space is an error":              {spaceStatus: http.StatusNotFound},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			_, server := newRouteServer(t, map[string][]routeResponse{
				"GET " + propertyRoute: {{status: http.StatusNotFound, body: `{"errors":[{"status":404,"code":"NOT_FOUND","title":"Not Found"}]}`}},
				"GET " + spaceRoute:    {{status: tt.spaceStatus, body: spaceBody}},
			})
			subject := &spacePropertyResource{client: NewService(newTestClient(t, server))}
			schemaResp, identityResp := resourceSchemas(t, subject)
			state := stateOf(t, schemaResp, &spacePropertyResourceModel{
				SpaceID: types.StringValue("229378"), ID: types.StringValue("77"), Key: types.StringValue("settings"),
				Value: jsontypes.NewNormalizedValue(`1`), VersionNumber: types.Int64Value(1),
			})
			resp := &resource.ReadResponse{State: state, Identity: emptyIdentity(identityResp)}
			subject.Read(ctx, resource.ReadRequest{State: state}, resp)
			if removed := resp.State.Raw.IsNull(); removed != tt.wantRemoved {
				t.Fatalf("removed = %v, want %v (diagnostics %v)", removed, tt.wantRemoved, resp.Diagnostics)
			}
			if resp.Diagnostics.HasError() == tt.wantRemoved {
				t.Errorf("diagnostics = %v", resp.Diagnostics)
			}
		})
	}
}

func TestSpacePropertyImportValidatesIDs(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		id      string
		wantErr bool
	}{
		"numeric pair":        {id: "229378,77"},
		"space key":           {id: "~owner,77", wantErr: true},
		"missing property id": {id: "229378", wantErr: true},
		"non-numeric id":      {id: "229378,abc", wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			subject := &spacePropertyResource{}
			schemaResp, identityResp := resourceSchemas(t, subject)
			resp := &resource.ImportStateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
			subject.ImportState(ctx, resource.ImportStateRequest{ID: tt.id}, resp)
			if resp.Diagnostics.HasError() != tt.wantErr {
				t.Errorf("diagnostics = %v, wantErr %v", resp.Diagnostics, tt.wantErr)
			}
		})
	}
}

const classificationRoute = "/wiki/api/v2/spaces/229378/classification-level/default"

func TestDefaultClassificationLevelPutConfirmsRead(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		readBody string
		wantErr  bool
	}{
		"matching read":  {readBody: `{"id":"level-1","name":"Internal","status":"PUBLISHED","order":1}`},
		"different read": {readBody: `{"id":"level-2"}`, wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			fake, server := newRouteServer(t, map[string][]routeResponse{
				"PUT " + classificationRoute: {{status: http.StatusNoContent}},
				"GET " + classificationRoute: {{status: http.StatusOK, body: tt.readBody}},
			})
			subject := &defaultClassificationLevelResource{client: NewService(newTestClient(t, server))}
			schemaResp, identityResp := resourceSchemas(t, subject)
			plan := stateOf(t, schemaResp, &defaultClassificationLevelResourceModel{SpaceID: types.StringValue("229378"), ClassificationLevelID: types.StringValue("level-1")})
			resp := &resource.CreateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
			subject.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(plan)}, resp)
			if resp.Diagnostics.HasError() != tt.wantErr {
				t.Fatalf("diagnostics = %v, wantErr %v", resp.Diagnostics, tt.wantErr)
			}
			if sent := fake.bodies("PUT " + classificationRoute); len(sent) != 1 || !jsonEqual(t, sent[0], `{"id":"level-1"}`) {
				t.Errorf("PUT bodies = %q", sent)
			}
		})
	}
}

func TestDefaultClassificationLevelNotFound(t *testing.T) {
	t.Parallel()
	notFound := routeResponse{status: http.StatusNotFound, body: `{"errors":[{"status":404,"code":"NOT_FOUND","title":"Feature is disabled"}]}`}
	tests := map[string]struct {
		spaceStatus int
		wantGone    bool
	}{
		"readable space means no default applies": {spaceStatus: http.StatusOK, wantGone: true},
		"unreadable space is an error":            {spaceStatus: http.StatusNotFound},
	}
	for name, tt := range tests {
		t.Run("read/"+name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			_, server := newRouteServer(t, map[string][]routeResponse{
				"GET " + classificationRoute: {notFound},
				"GET " + spaceRoute:          {{status: tt.spaceStatus, body: spaceBody}},
			})
			subject := &defaultClassificationLevelResource{client: NewService(newTestClient(t, server))}
			schemaResp, identityResp := resourceSchemas(t, subject)
			state := stateOf(t, schemaResp, &defaultClassificationLevelResourceModel{SpaceID: types.StringValue("229378"), ClassificationLevelID: types.StringValue("level-1")})
			resp := &resource.ReadResponse{State: state, Identity: emptyIdentity(identityResp)}
			subject.Read(ctx, resource.ReadRequest{State: state}, resp)
			if resp.State.Raw.IsNull() != tt.wantGone || resp.Diagnostics.HasError() == tt.wantGone {
				t.Fatalf("state null = %v, diagnostics = %v; want removed = %v", resp.State.Raw.IsNull(), resp.Diagnostics, tt.wantGone)
			}
		})
		t.Run("delete/"+name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			_, server := newRouteServer(t, map[string][]routeResponse{
				"DELETE " + classificationRoute: {notFound},
				"GET " + classificationRoute:    {notFound},
				"GET " + spaceRoute:             {{status: tt.spaceStatus, body: spaceBody}},
			})
			subject := &defaultClassificationLevelResource{client: NewService(newTestClient(t, server))}
			schemaResp, _ := resourceSchemas(t, subject)
			state := stateOf(t, schemaResp, &defaultClassificationLevelResourceModel{SpaceID: types.StringValue("229378"), ClassificationLevelID: types.StringValue("level-1")})
			resp := &resource.DeleteResponse{State: state}
			subject.Delete(ctx, resource.DeleteRequest{State: state}, resp)
			if resp.Diagnostics.HasError() == tt.wantGone {
				t.Fatalf("diagnostics = %v, want success = %v", resp.Diagnostics, tt.wantGone)
			}
		})
	}
}

func TestDefaultClassificationLevelCreateKeepsStateWhenConfirmFails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, server := newRouteServer(t, map[string][]routeResponse{
		"PUT " + classificationRoute: {{status: http.StatusNoContent}},
		"GET " + classificationRoute: {{status: http.StatusBadRequest, body: `{}`}},
	})
	subject := &defaultClassificationLevelResource{client: NewService(newTestClient(t, server))}
	schemaResp, identityResp := resourceSchemas(t, subject)
	plan := stateOf(t, schemaResp, &defaultClassificationLevelResourceModel{SpaceID: types.StringValue("229378"), ClassificationLevelID: types.StringValue("level-1")})
	resp := &resource.CreateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
	subject.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(plan)}, resp)
	if !resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
		t.Fatalf("diagnostics = %v, state null = %v; want an error with state written", resp.Diagnostics, resp.State.Raw.IsNull())
	}
}

func TestSpacePropertyKeepsLargeIntegers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const value = `{"n":9007199254740993}`
	fake, server := newRouteServer(t, map[string][]routeResponse{
		"POST " + propertiesRoute: {{status: http.StatusCreated, body: propertyBody(value, 1)}},
	})
	subject := &spacePropertyResource{client: NewService(newTestClient(t, server))}
	schemaResp, identityResp := resourceSchemas(t, subject)
	plan := stateOf(t, schemaResp, &spacePropertyResourceModel{
		SpaceID: types.StringValue("229378"), ID: types.StringUnknown(), Key: types.StringValue("settings"),
		Value: jsontypes.NewNormalizedValue(value), VersionNumber: types.Int64Unknown(),
	})
	resp := &resource.CreateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
	subject.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(plan)}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("diagnostics = %v", resp.Diagnostics)
	}
	if sent := fake.bodies("POST " + propertiesRoute); len(sent) != 1 || !strings.Contains(sent[0], "9007199254740993") {
		t.Errorf("POST bodies = %q, want the integer unchanged", sent)
	}
	var got spacePropertyResourceModel
	resp.Diagnostics.Append(resp.State.Get(ctx, &got)...)
	if !strings.Contains(got.Value.ValueString(), "9007199254740993") {
		t.Errorf("state value = %s, want the integer unchanged", got.Value.ValueString())
	}
}

func TestSpacePropertyCreateUnreadableBodyIsNotAmbiguous(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, server := newRouteServer(t, map[string][]routeResponse{
		"POST " + propertiesRoute: {{status: http.StatusCreated, body: `{"id":"77"}`}},
	})
	subject := &spacePropertyResource{client: NewService(newTestClient(t, server))}
	schemaResp, identityResp := resourceSchemas(t, subject)
	plan := stateOf(t, schemaResp, &spacePropertyResourceModel{
		SpaceID: types.StringValue("229378"), ID: types.StringUnknown(), Key: types.StringValue("settings"),
		Value: jsontypes.NewNormalizedValue(`1`), VersionNumber: types.Int64Unknown(),
	})
	resp := &resource.CreateResponse{State: emptyState(schemaResp), Identity: emptyIdentity(identityResp)}
	subject.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(plan)}, resp)
	if !resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
		t.Fatalf("diagnostics = %v, state null = %v; want an error with the returned id in state", resp.Diagnostics, resp.State.Raw.IsNull())
	}
	var got spacePropertyResourceModel
	resp.Diagnostics.Append(resp.State.Get(ctx, &got)...)
	if got.ID.ValueString() != "77" {
		t.Errorf("state id = %q, want 77", got.ID.ValueString())
	}
}

func TestSpacePropertyDeleteNotFound(t *testing.T) {
	t.Parallel()
	notFound := routeResponse{status: http.StatusNotFound, body: `{"errors":[{"status":404,"code":"NOT_FOUND","title":"Not Found"}]}`}
	tests := map[string]struct {
		spaceStatus int
		wantErr     bool
	}{
		"readable space means the property is gone": {spaceStatus: http.StatusOK},
		"unreadable space is an error":              {spaceStatus: http.StatusNotFound, wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			_, server := newRouteServer(t, map[string][]routeResponse{
				"DELETE " + propertyRoute: {notFound},
				"GET " + propertyRoute:    {notFound},
				"GET " + spaceRoute:       {{status: tt.spaceStatus, body: spaceBody}},
			})
			subject := &spacePropertyResource{client: NewService(newTestClient(t, server))}
			schemaResp, _ := resourceSchemas(t, subject)
			state := stateOf(t, schemaResp, &spacePropertyResourceModel{
				SpaceID: types.StringValue("229378"), ID: types.StringValue("77"), Key: types.StringValue("settings"),
				Value: jsontypes.NewNormalizedValue(`1`), VersionNumber: types.Int64Value(1),
			})
			resp := &resource.DeleteResponse{State: state}
			subject.Delete(ctx, resource.DeleteRequest{State: state}, resp)
			if resp.Diagnostics.HasError() != tt.wantErr {
				t.Fatalf("diagnostics = %v, wantErr %v", resp.Diagnostics, tt.wantErr)
			}
		})
	}
}
