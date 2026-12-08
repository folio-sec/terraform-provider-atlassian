package graphql

import (
	"context"
	"fmt"

	gqlclient "github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence/graphql"
	"github.com/folio-sec/terraform-provider-atlassian/internal/docs"
	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &systemOperationRoleConfigurationResource{}
	_ resource.ResourceWithIdentity    = &systemOperationRoleConfigurationResource{}
	_ resource.ResourceWithImportState = &systemOperationRoleConfigurationResource{}
)

// systemOperationValidators holds the ConfluenceSystemOperation enum except
// FALLBACK_ROLE. The configurations query did not list FALLBACK_ROLE on a live
// site, so a write to it could not be confirmed by a read.
var systemOperationValidators = []validator.String{stringvalidator.OneOf(
	"COMPANY_HUB_ADMIN", "COMPANY_HUB_VIEWER", "DEFAULT_GUEST_ASSIGNMENT", "ECOSYSTEM_APP_WRITE",
	"RECOVER_SPACE", "SPACE_OWNER",
)}

type systemOperationRoleConfigurationResource struct{ client *Service }

type systemOperationRoleConfigurationModel struct {
	SystemOperation types.String `tfsdk:"system_operation"`
	RoleID          types.String `tfsdk:"role_id"`
	DefaultRoleID   types.String `tfsdk:"default_role_id"`
}

type systemOperationIdentity struct {
	SystemOperation types.String `tfsdk:"system_operation"`
}

// NewSystemOperationRoleConfigurationResource returns the resource that
// manages the role of one Confluence system operation.
func NewSystemOperationRoleConfigurationResource() resource.Resource {
	return &systemOperationRoleConfigurationResource{}
}

func (r *systemOperationRoleConfigurationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_system_operation_role_configuration"
}

func (r *systemOperationRoleConfigurationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: docs.Description(
			"Manages the space role a Confluence system operation grants, such as which role makes a principal the owner of a space (`SPACE_OWNER`).",
			undocumentedAPI, unscopedTokenOnly,
			docs.Callout{Sigil: docs.Warning, Label: "Warning", Text: "Destroying this resource clears the override, so the operation falls back to `default_role_id`. A cleared override is stored as no role, which differs from an override that names the default role, even though both grant the same role."},
			writeOnce,
			docs.Callout{Sigil: docs.Info, Label: "Tip", Text: "An operation that already has an override cannot be created, because that would replace it. A site may hold an override for every operation, including one that names the default role; import the operation instead, with the system operation name."},
		) + scopesNote,
		Attributes: map[string]schema.Attribute{
			"system_operation": schema.StringAttribute{
				Description: "System operation, one of `COMPANY_HUB_ADMIN`, `COMPANY_HUB_VIEWER`, `DEFAULT_GUEST_ASSIGNMENT`, `ECOSYSTEM_APP_WRITE`, `RECOVER_SPACE`, or `SPACE_OWNER`.",
				Required:    true, Validators: systemOperationValidators,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"role_id": schema.StringAttribute{Description: "ID of the space role the operation grants.", Required: true, Validators: []validator.String{validation.NonBlank}},
			"default_role_id": schema.StringAttribute{
				Description:   "ID of the role the operation grants when no override is set.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *systemOperationRoleConfigurationResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"system_operation": identityschema.StringAttribute{Description: "System operation.", RequiredForImport: true},
	}}
}

func (r *systemOperationRoleConfigurationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if service := configuredService(req.ProviderData, &resp.Diagnostics); service != nil {
		r.client = service
	}
}

func (r *systemOperationRoleConfigurationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan systemOperationRoleConfigurationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Destroy clears the override, so creating over one set outside
	// Terraform would replace it now and erase it later.
	existing, err := r.find(ctx, plan.SystemOperation.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to check existing Confluence system operation role", err.Error())
		return
	}
	if existing != nil && existing.RoleID != nil {
		resp.Diagnostics.AddError("Confluence system operation role is already overridden", fmt.Sprintf("%s already has the role override %s. Import it instead of replacing an override Terraform does not own.", plan.SystemOperation.ValueString(), *existing.RoleID))
		return
	}
	r.write(ctx, req.Plan, true, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *systemOperationRoleConfigurationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan, false, &resp.State, resp.Identity, &resp.Diagnostics)
}

// write sets the override and confirms it with a read. Whatever the read
// observed is written to state, so an override that was applied is never left
// outside Terraform's knowledge. creating marks a Create, whose state starts
// empty.
func (r *systemOperationRoleConfigurationResource) write(ctx context.Context, planIn tfsdk.Plan, creating bool, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diagnostics *diag.Diagnostics) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(diagnostics)
		return
	}
	var plan systemOperationRoleConfigurationModel
	diagnostics.Append(planIn.Get(ctx, &plan)...)
	if diagnostics.HasError() {
		return
	}
	operation, roleID := plan.SystemOperation.ValueString(), plan.RoleID.ValueString()
	mutationErr := r.client.SetSystemOperationRoleConfiguration(ctx, operation, &roleID)
	if mutationErr != nil && !gqlclient.OutcomeMayBeAmbiguous(mutationErr) {
		diagnostics.AddError("Unable to set Confluence system operation role", mutationErr.Error())
		return
	}
	actual, readErr := r.find(ctx, operation)
	switch {
	case readErr == nil && actual != nil:
		diagnostics.Append(state.Set(ctx, systemOperationState(*actual))...)
		diagnostics.Append(identity.Set(ctx, &systemOperationIdentity{SystemOperation: plan.SystemOperation})...)
		if actual.RoleID != nil && *actual.RoleID == roleID {
			return
		}
	case readErr == nil:
		// The operation is no longer listed, so there is nothing to keep.
		state.RemoveResource(ctx)
	case creating:
		// The override may have been applied and nothing confirms either
		// way: record the operation without a role for the next refresh to
		// settle. Null, because Terraform rejects unknown values in an apply
		// result.
		plan.RoleID = types.StringNull()
		plan.DefaultRoleID = types.StringNull()
		diagnostics.Append(state.Set(ctx, &plan)...)
		diagnostics.Append(identity.Set(ctx, &systemOperationIdentity{SystemOperation: plan.SystemOperation})...)
	}
	switch {
	case readErr != nil:
		diagnostics.AddError("Unable to confirm Confluence system operation role", fmt.Sprintf("%s; the confirming read failed: %s", errOrSucceeded(mutationErr), readErr))
	case actual == nil:
		diagnostics.AddError("Unable to confirm Confluence system operation role", fmt.Sprintf("%s; a read afterwards did not list %s.", errOrSucceeded(mutationErr), operation))
	default:
		diagnostics.AddError("Unable to confirm Confluence system operation role", fmt.Sprintf("%s; a read afterwards returned role %s instead of %s.", errOrSucceeded(mutationErr), displayRole(actual.RoleID), roleID))
	}
}

func (r *systemOperationRoleConfigurationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state systemOperationRoleConfigurationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	actual, err := r.find(ctx, state.SystemOperation.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence system operation role", err.Error())
		return
	}
	if actual == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, systemOperationState(*actual))...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &systemOperationIdentity{SystemOperation: state.SystemOperation})...)
}

func (r *systemOperationRoleConfigurationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state systemOperationRoleConfigurationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	operation := state.SystemOperation.ValueString()
	mutationErr := r.client.SetSystemOperationRoleConfiguration(ctx, operation, nil)
	if mutationErr != nil && !gqlclient.OutcomeMayBeAmbiguous(mutationErr) {
		resp.Diagnostics.AddError("Unable to clear Confluence system operation role", mutationErr.Error())
		return
	}
	actual, readErr := r.find(ctx, operation)
	switch {
	case readErr != nil:
		resp.Diagnostics.AddError("Unable to confirm Confluence system operation role was cleared", fmt.Sprintf("%s; the confirming read failed: %s", errOrSucceeded(mutationErr), readErr))
	case actual != nil && actual.RoleID != nil:
		resp.Diagnostics.AddError("Unable to confirm Confluence system operation role was cleared", fmt.Sprintf("%s; a read afterwards still returned role %s.", errOrSucceeded(mutationErr), *actual.RoleID))
	}
}

func (r *systemOperationRoleConfigurationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importSingleKey(ctx, req, resp, "system_operation", systemOperationValidators,
		func(v types.String) systemOperationIdentity { return systemOperationIdentity{SystemOperation: v} },
		func(i systemOperationIdentity) types.String { return i.SystemOperation })
}

func (r *systemOperationRoleConfigurationResource) find(ctx context.Context, operation string) (*SystemOperationRoleConfiguration, error) {
	configurations, err := r.client.GetSystemOperationRoleConfigurations(ctx)
	if err != nil {
		return nil, err
	}
	for i := range configurations {
		if configurations[i].SystemOperation == operation {
			return &configurations[i], nil
		}
	}
	return nil, nil
}

// systemOperationState maps a configuration to state. A cleared override has
// no role, which state records as null so the next plan sets it again.
func systemOperationState(c SystemOperationRoleConfiguration) *systemOperationRoleConfigurationModel {
	return &systemOperationRoleConfigurationModel{
		SystemOperation: types.StringValue(c.SystemOperation),
		RoleID:          types.StringPointerValue(c.RoleID),
		DefaultRoleID:   types.StringValue(c.DefaultRoleID),
	}
}

func displayRole(roleID *string) string {
	if roleID == nil {
		return "none"
	}
	return *roleID
}
