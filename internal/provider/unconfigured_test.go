package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func callWithoutPanic(t *testing.T, name string, call func()) {
	t.Helper()
	defer func() {
		if recovered := recover(); recovered != nil {
			t.Errorf("%s panicked without provider data: %v", name, recovered)
		}
	}()
	call()
}

// requireNotConfigured checks the guard fired, not some earlier failure such
// as decoding the null request.
func requireNotConfigured(t *testing.T, name string, diagnostics diag.Diagnostics) {
	t.Helper()
	for _, d := range diagnostics.Errors() {
		if d.Summary() == "Provider is not configured" {
			return
		}
	}
	t.Errorf("%s without provider data: diagnostics = %v, want the not-configured error", name, diagnostics)
}

// Terraform still reads data sources and refreshes resources while a provider
// argument is unknown, which leaves the provider without a client.
func TestDataSourcesWithoutProviderData(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, constructor := range New("test")().DataSources(ctx) {
		ds := constructor()
		var metadata datasource.MetadataResponse
		ds.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "atlassian"}, &metadata)
		name := metadata.TypeName
		if configurable, ok := ds.(datasource.DataSourceWithConfigure); ok {
			var resp datasource.ConfigureResponse
			configurable.Configure(ctx, datasource.ConfigureRequest{}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("%s.Configure() without provider data: %v", name, resp.Diagnostics)
			}
		}
		var schemaResp datasource.SchemaResponse
		ds.Schema(ctx, datasource.SchemaRequest{}, &schemaResp)
		objectType := schemaResp.Schema.Type().TerraformType(ctx)
		resp := datasource.ReadResponse{State: tfsdk.State{Raw: tftypes.NewValue(objectType, nil), Schema: schemaResp.Schema}}
		callWithoutPanic(t, name+".Read", func() {
			ds.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Raw: tftypes.NewValue(objectType, nil), Schema: schemaResp.Schema}}, &resp)
		})
		requireNotConfigured(t, name+".Read", resp.Diagnostics)
	}
}

// Methods that never call the client, and so have no guard.
var (
	noClientUpdate = map[string]bool{
		"atlassian_organization_group":                             true,
		"atlassian_organization_group_membership":                  true,
		"atlassian_organization_group_role_assignment":             true,
		"atlassian_organization_user_organization_role_assignment": true,
		"atlassian_organization_user_role_assignment":              true,
	}
	noClientDelete = map[string]bool{
		"atlassian_confluence_space_role_assignments": true,
		// Confluence cannot reset these settings, so Delete only forgets them.
		"atlassian_confluence_space_settings":         true,
		"atlassian_confluence_audit_retention_period": true,
	}
)

// clientImportIDs holds a valid import ID for each resource whose ImportState
// calls the client; the others only write state.
var clientImportIDs = map[string]string{
	"atlassian_confluence_default_space_role_assignment": "GROUP,group-id",
	"atlassian_data_security_policy":                     "org,policy",
	"atlassian_organization_policy":                      "org,policy",
	"atlassian_confluence_space_principal_permissions":   "123,user,abc",
	"atlassian_confluence_space_role_assignment":         "123,USER,abc",
}

func TestResourcesWithoutProviderData(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, constructor := range New("test")().Resources(ctx) {
		r := constructor()
		var metadata resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "atlassian"}, &metadata)
		name := metadata.TypeName
		if configurable, ok := r.(resource.ResourceWithConfigure); ok {
			var resp resource.ConfigureResponse
			configurable.Configure(ctx, resource.ConfigureRequest{}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("%s.Configure() without provider data: %v", name, resp.Diagnostics)
			}
		}
		var schemaResp resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
		objectType := schemaResp.Schema.Type().TerraformType(ctx)
		null := func() tftypes.Value { return tftypes.NewValue(objectType, nil) }
		state := func() tfsdk.State { return tfsdk.State{Raw: null(), Schema: schemaResp.Schema} }
		plan := tfsdk.Plan{Raw: null(), Schema: schemaResp.Schema}
		config := tfsdk.Config{Raw: null(), Schema: schemaResp.Schema}

		read := resource.ReadResponse{State: state()}
		callWithoutPanic(t, name+".Read", func() { r.Read(ctx, resource.ReadRequest{State: state()}, &read) })
		requireNotConfigured(t, name+".Read", read.Diagnostics)

		create := resource.CreateResponse{State: state()}
		callWithoutPanic(t, name+".Create", func() { r.Create(ctx, resource.CreateRequest{Plan: plan, Config: config}, &create) })
		requireNotConfigured(t, name+".Create", create.Diagnostics)

		update := resource.UpdateResponse{State: state()}
		callWithoutPanic(t, name+".Update", func() {
			r.Update(ctx, resource.UpdateRequest{Plan: plan, Config: config, State: state()}, &update)
		})
		if !noClientUpdate[name] {
			requireNotConfigured(t, name+".Update", update.Diagnostics)
		}

		var deleteResp resource.DeleteResponse
		callWithoutPanic(t, name+".Delete", func() { r.Delete(ctx, resource.DeleteRequest{State: state()}, &deleteResp) })
		if !noClientDelete[name] {
			requireNotConfigured(t, name+".Delete", deleteResp.Diagnostics)
		}

		// The guard follows identifier validation, so only a valid ID reaches it.
		if id, ok := clientImportIDs[name]; ok {
			importer := r.(resource.ResourceWithImportState)
			importResp := resource.ImportStateResponse{State: state()}
			if withIdentity, ok := r.(resource.ResourceWithIdentity); ok {
				var identitySchema resource.IdentitySchemaResponse
				withIdentity.IdentitySchema(ctx, resource.IdentitySchemaRequest{}, &identitySchema)
				importResp.Identity = &tfsdk.ResourceIdentity{
					Raw:    tftypes.NewValue(identitySchema.IdentitySchema.Type().TerraformType(ctx), nil),
					Schema: identitySchema.IdentitySchema,
				}
			}
			callWithoutPanic(t, name+".ImportState", func() {
				importer.ImportState(ctx, resource.ImportStateRequest{ID: id}, &importResp)
			})
			requireNotConfigured(t, name+".ImportState", importResp.Diagnostics)
		}
	}
}
