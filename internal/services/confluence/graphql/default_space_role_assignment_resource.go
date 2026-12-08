package graphql

import (
	"context"
	"fmt"
	"strings"

	gqlclient "github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence/graphql"
	"github.com/folio-sec/terraform-provider-atlassian/internal/docs"
	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

var (
	_ resource.Resource                = &defaultSpaceRoleAssignmentResource{}
	_ resource.ResourceWithIdentity    = &defaultSpaceRoleAssignmentResource{}
	_ resource.ResourceWithImportState = &defaultSpaceRoleAssignmentResource{}
	_ resource.ResourceWithConfigure   = &defaultSpaceRoleAssignmentResource{}
)

// The principal types are the RoleAssignmentPrincipalType enum. This is wider
// than atlassian_confluence_space_role_assignment, which accepts only GROUP
// and USER, because the defaults the admin UI manages include an ACCESS_CLASS
// principal (all Confluence administrators). Only GROUP was exercised in the
// live write test.
var (
	defaultPrincipalTypeValidators = []validator.String{stringvalidator.OneOf("ACCESS_CLASS", "AGENT", "APP", "GROUP", "USER")}
	defaultPrincipalIDValidators   = []validator.String{validation.NonBlank}
)

type defaultSpaceRoleAssignmentResource struct{ client *Service }

type defaultSpaceRoleAssignmentModel struct {
	ID        types.String `tfsdk:"id"`
	Principal types.Object `tfsdk:"principal"`
	RoleID    types.String `tfsdk:"role_id"`
}

type principalModel struct {
	PrincipalType types.String `tfsdk:"principal_type"`
	PrincipalID   types.String `tfsdk:"principal_id"`
}

func principalAttributeTypes() map[string]attr.Type {
	return map[string]attr.Type{"principal_type": types.StringType, "principal_id": types.StringType}
}

type defaultSpaceRoleAssignmentIdentity struct {
	PrincipalType types.String `tfsdk:"principal_type"`
	PrincipalID   types.String `tfsdk:"principal_id"`
}

// NewDefaultSpaceRoleAssignmentResource returns the resource that manages one
// principal's default space role.
func NewDefaultSpaceRoleAssignmentResource() resource.Resource {
	return &defaultSpaceRoleAssignmentResource{}
}

func (r *defaultSpaceRoleAssignmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_default_space_role_assignment"
}

func (r *defaultSpaceRoleAssignmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	requiredReplace := func(description string, validators []validator.String) schema.StringAttribute {
		return schema.StringAttribute{
			Description: description, Required: true, Validators: validators,
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: docs.Description(
			"Manages the role one principal receives by default in newly created Confluence spaces. Other principals' defaults and existing spaces are left as they are.",
			undocumentedAPI, unscopedTokenOnly,
			docs.Callout{Sigil: docs.Warning, Label: "Warning", Text: "Destroying this resource removes the principal from the defaults. Spaces created afterwards no longer grant it a role; existing spaces keep their assignments."},
			writeOnce,
			docs.Callout{Sigil: docs.Info, Label: "Tip", Text: "A principal that already has a default role cannot be created, because that would overwrite it. Import the existing default instead, with the ID `PRINCIPAL_TYPE,principal_id`."},
		) + scopesNote,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "Composite identifier `PRINCIPAL_TYPE,principal_id`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"principal": schema.SingleNestedAttribute{
				Description: "Principal that receives the role.", Required: true,
				Attributes: map[string]schema.Attribute{
					"principal_type": requiredReplace("Principal type: `ACCESS_CLASS`, `AGENT`, `APP`, `GROUP`, or `USER`.", defaultPrincipalTypeValidators),
					"principal_id":   requiredReplace("ID of the principal: a group ID, an account ID, or an access class such as `all-product-admins`.", defaultPrincipalIDValidators),
				},
			},
			"role_id": schema.StringAttribute{Description: "ID of the space role.", Required: true, Validators: []validator.String{validation.NonBlank}},
		},
	}
}

func (r *defaultSpaceRoleAssignmentResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"principal_type": identityschema.StringAttribute{Description: "Principal type.", RequiredForImport: true},
		"principal_id":   identityschema.StringAttribute{Description: "ID of the principal.", RequiredForImport: true},
	}}
}

func (r *defaultSpaceRoleAssignmentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if service := configuredService(req.ProviderData, &resp.Diagnostics); service != nil {
		r.client = service
	}
}

func (r *defaultSpaceRoleAssignmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan defaultSpaceRoleAssignmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	principal, diagnostics := principalFromModel(ctx, plan.Principal)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The set mutation upserts, so creating over an existing default would
	// silently replace a role Terraform does not own.
	existing, err := r.find(ctx, principal)
	if err != nil {
		resp.Diagnostics.AddError("Unable to check existing Confluence default space role", err.Error())
		return
	}
	if existing != nil {
		resp.Diagnostics.AddError("Confluence default space role already exists", fmt.Sprintf("%s %s already has the default role %s. Import it instead of overwriting a default Terraform does not own.", principal.Type, principal.ID, existing.RoleID))
		return
	}
	r.apply(ctx, principal, plan, true, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *defaultSpaceRoleAssignmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan defaultSpaceRoleAssignmentModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	principal, diagnostics := principalFromModel(ctx, plan.Principal)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, principal, plan, false, &resp.State, resp.Identity, &resp.Diagnostics)
}

// apply sets the role and confirms it with a read. Whatever the read observed
// is written to state, so a default that was applied is never left outside
// Terraform's knowledge. creating marks a Create, whose state starts empty.
func (r *defaultSpaceRoleAssignmentResource) apply(ctx context.Context, principal Principal, plan defaultSpaceRoleAssignmentModel, creating bool, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diagnostics *diag.Diagnostics) {
	stateIdentity := &defaultSpaceRoleAssignmentIdentity{PrincipalType: types.StringValue(principal.Type), PrincipalID: types.StringValue(principal.ID)}
	plan.ID = types.StringValue(principalID(principal))
	roleID := plan.RoleID.ValueString()
	mutationErr := r.client.SetDefaultSpaceRoleAssignment(ctx, principal, roleID)
	if mutationErr != nil && !gqlclient.OutcomeMayBeAmbiguous(mutationErr) {
		diagnostics.AddError("Unable to set Confluence default space role", mutationErr.Error())
		return
	}
	actual, readErr := r.find(ctx, principal)
	switch {
	case readErr == nil && actual != nil:
		plan.RoleID = types.StringValue(actual.RoleID)
		diagnostics.Append(state.Set(ctx, &plan)...)
		diagnostics.Append(identity.Set(ctx, stateIdentity)...)
		if actual.RoleID == roleID {
			return
		}
	case readErr == nil:
		// The read proves there is no default to keep in state.
		state.RemoveResource(ctx)
	case creating:
		// The mutation may have been applied and nothing confirms either
		// way. Create checked that the principal had no default, so a default
		// found later is this one: record it without a role for the next
		// refresh to settle, rather than leave it outside Terraform. Null,
		// because Terraform rejects unknown values in an apply result.
		plan.RoleID = types.StringNull()
		diagnostics.Append(state.Set(ctx, &plan)...)
		diagnostics.Append(identity.Set(ctx, stateIdentity)...)
	}
	switch {
	case readErr != nil:
		diagnostics.AddError("Unable to confirm Confluence default space role", fmt.Sprintf("%v; the confirming read failed: %s", errOrSucceeded(mutationErr), readErr))
	case actual == nil:
		diagnostics.AddError("Unable to confirm Confluence default space role", fmt.Sprintf("%v; a read afterwards did not list the principal among the defaults.", errOrSucceeded(mutationErr)))
	default:
		diagnostics.AddError("Unable to confirm Confluence default space role", fmt.Sprintf("%v; a read afterwards returned role %s instead of %s.", errOrSucceeded(mutationErr), actual.RoleID, roleID))
	}
}

func (r *defaultSpaceRoleAssignmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state defaultSpaceRoleAssignmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	principal, diagnostics := principalFromModel(ctx, state.Principal)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	actual, err := r.find(ctx, principal)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence default space role", err.Error())
		return
	}
	// The list is read in full with the caller's own credential, so a missing
	// principal is absent rather than hidden.
	if actual == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.ID = types.StringValue(principalID(principal))
	state.RoleID = types.StringValue(actual.RoleID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &defaultSpaceRoleAssignmentIdentity{PrincipalType: types.StringValue(principal.Type), PrincipalID: types.StringValue(principal.ID)})...)
}

func (r *defaultSpaceRoleAssignmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state defaultSpaceRoleAssignmentModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	principal, diagnostics := principalFromModel(ctx, state.Principal)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	mutationErr := r.client.DeleteDefaultSpaceRoleAssignment(ctx, principal)
	if mutationErr != nil && !gqlclient.OutcomeMayBeAmbiguous(mutationErr) {
		resp.Diagnostics.AddError("Unable to delete Confluence default space role", mutationErr.Error())
		return
	}
	actual, readErr := r.find(ctx, principal)
	switch {
	case readErr != nil:
		resp.Diagnostics.AddError("Unable to confirm Confluence default space role deletion", fmt.Sprintf("%v; the confirming read failed: %s", errOrSucceeded(mutationErr), readErr))
	case actual != nil:
		resp.Diagnostics.AddError("Unable to confirm Confluence default space role deletion", fmt.Sprintf("%v; a read afterwards still listed the principal with role %s.", errOrSucceeded(mutationErr), actual.RoleID))
	}
}

func (r *defaultSpaceRoleAssignmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var identity defaultSpaceRoleAssignmentIdentity
	switch {
	case req.ID != "":
		parts := strings.Split(req.ID, ",")
		if len(parts) != 2 {
			resp.Diagnostics.AddError("Invalid import identifier", "Expected PRINCIPAL_TYPE,principal_id.")
			return
		}
		identity = defaultSpaceRoleAssignmentIdentity{PrincipalType: types.StringValue(strings.TrimSpace(parts[0])), PrincipalID: types.StringValue(strings.TrimSpace(parts[1]))}
	case req.Identity != nil:
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		identity = defaultSpaceRoleAssignmentIdentity{PrincipalType: types.StringValue(strings.TrimSpace(identity.PrincipalType.ValueString())), PrincipalID: types.StringValue(strings.TrimSpace(identity.PrincipalID.ValueString()))}
	default:
		resp.Diagnostics.AddError("Invalid import identifier", "Expected either a string ID or a resource identity.")
		return
	}
	resp.Diagnostics.Append(validation.RunString(ctx, path.Root("principal_type"), identity.PrincipalType, defaultPrincipalTypeValidators)...)
	resp.Diagnostics.Append(validation.RunString(ctx, path.Root("principal_id"), identity.PrincipalID, defaultPrincipalIDValidators)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	principal := Principal{Type: identity.PrincipalType.ValueString(), ID: identity.PrincipalID.ValueString()}
	actual, err := r.find(ctx, principal)
	if err != nil {
		resp.Diagnostics.AddError("Unable to import Confluence default space role", err.Error())
		return
	}
	if actual == nil {
		resp.Diagnostics.AddError("Unable to import Confluence default space role", fmt.Sprintf("%s %s has no default space role.", principal.Type, principal.ID))
		return
	}
	principalObject, diagnostics := types.ObjectValueFrom(ctx, principalAttributeTypes(), principalModel(identity))
	resp.Diagnostics.Append(diagnostics...)
	state := defaultSpaceRoleAssignmentModel{ID: types.StringValue(principalID(principal)), Principal: principalObject, RoleID: types.StringValue(actual.RoleID)}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &identity)...)
}

// find returns the principal's default, or nil when it has none.
func (r *defaultSpaceRoleAssignmentResource) find(ctx context.Context, principal Principal) (*DefaultSpaceRoleAssignment, error) {
	assignments, err := r.client.GetDefaultSpaceRoleAssignments(ctx)
	if err != nil {
		return nil, err
	}
	var found *DefaultSpaceRoleAssignment
	for i := range assignments {
		if assignments[i].Principal != principal {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("the defaults list %s %s more than once", principal.Type, principal.ID)
		}
		found = &assignments[i]
	}
	return found, nil
}

func principalFromModel(ctx context.Context, object types.Object) (Principal, diag.Diagnostics) {
	var model principalModel
	diagnostics := object.As(ctx, &model, basetypes.ObjectAsOptions{})
	return Principal{Type: model.PrincipalType.ValueString(), ID: model.PrincipalID.ValueString()}, diagnostics
}

func principalID(principal Principal) string { return principal.Type + "," + principal.ID }
