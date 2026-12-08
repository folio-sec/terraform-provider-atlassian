package graphql

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	gqlclient "github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence/graphql"
	"github.com/folio-sec/terraform-provider-atlassian/internal/docs"
	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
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
	_ resource.Resource                = &sitePermissionGroupResource{}
	_ resource.ResourceWithIdentity    = &sitePermissionGroupResource{}
	_ resource.ResourceWithImportState = &sitePermissionGroupResource{}
)

var groupIDValidators = []validator.String{validation.NonBlank}

type sitePermissionGroupResource struct{ client *Service }

type sitePermissionGroupModel struct {
	GroupID    types.String `tfsdk:"group_id"`
	Operations types.Set    `tfsdk:"operations"`
}

type siteOperationModel struct {
	Operation  types.String `tfsdk:"operation"`
	TargetType types.String `tfsdk:"target_type"`
}

func siteOperationAttributeTypes() map[string]attr.Type {
	return map[string]attr.Type{"operation": types.StringType, "target_type": types.StringType}
}

type sitePermissionGroupIdentity struct {
	GroupID types.String `tfsdk:"group_id"`
}

// NewSitePermissionGroupResource returns the resource that manages the site
// permissions of one group.
func NewSitePermissionGroupResource() resource.Resource { return &sitePermissionGroupResource{} }

func (r *sitePermissionGroupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_site_permission_group"
}

func (r *sitePermissionGroupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: docs.Description(
			"Manages the Confluence site permissions (global permissions) of one group: the complete set of operations the group holds. Other groups are left as they are.",
			undocumentedAPI, unscopedTokenOnly,
			docs.Callout{Sigil: docs.Warning, Label: "Warning", Text: "Destroying this resource revokes every operation the group holds, which removes the group from the site permissions. Operations granted outside Terraform are revoked on the next apply, because `operations` is the complete set."},
			writeOnce,
			docs.Callout{Sigil: docs.Info, Label: "Tip", Text: "A group that already holds a site permission cannot be created, because that would adopt it. Import the group instead, with the group ID."},
		) + scopesNote,
		Attributes: map[string]schema.Attribute{
			"group_id": schema.StringAttribute{
				Description: "ID of the group.", Required: true, Validators: groupIDValidators,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			// The operation and target type pairs are passed through as the API
			// reads and writes them. SitePermissionOperationType names the
			// operations differently, and its mapping to these pairs is not
			// documented, so the server's own error rejects an unknown pair.
			"operations": schema.SetNestedAttribute{
				Description: "Operations the group holds. Pairs seen on a live site are `use` on `personalSpace`, `create` on `space`, `administer` on `confluence`, and `external_collaborator_use` on `confluence`. A group with no operation has no site permission, so the set must not be empty.",
				Required:    true,
				Validators:  []validator.Set{setvalidator.SizeAtLeast(1)},
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"operation":   schema.StringAttribute{Description: "Operation, such as `create`.", Required: true, Validators: []validator.String{validation.NonBlank}},
					"target_type": schema.StringAttribute{Description: "Target type the operation applies to, such as `space`.", Required: true, Validators: []validator.String{validation.NonBlank}},
				}},
			},
		},
	}
}

func (r *sitePermissionGroupResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"group_id": identityschema.StringAttribute{Description: "ID of the group.", RequiredForImport: true},
	}}
}

func (r *sitePermissionGroupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if service := configuredService(req.ProviderData, &resp.Diagnostics); service != nil {
		r.client = service
	}
}

func (r *sitePermissionGroupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan sitePermissionGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	groupID := plan.GroupID.ValueString()
	// Adding an operation the group already holds is a no-op, so creating over
	// an existing group would adopt operations Terraform did not grant and
	// revoke them on destroy.
	current, err := r.find(ctx, groupID)
	if err != nil {
		resp.Diagnostics.AddError("Unable to check existing Confluence site permissions", err.Error())
		return
	}
	if current != nil {
		resp.Diagnostics.AddError("Confluence site permissions already exist", fmt.Sprintf("Group %s already holds site permissions. Import it instead of adopting permissions Terraform does not own.", groupID))
		return
	}
	r.apply(ctx, plan, nil, true, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *sitePermissionGroupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan sitePermissionGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The changes are computed from a fresh read, not from state, so an
	// operation granted or revoked outside Terraform since the refresh is
	// still brought to the configured set.
	current, err := r.find(ctx, plan.GroupID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence site permissions", err.Error())
		return
	}
	var held []SiteOperation
	if current != nil {
		held = current.Operations
	}
	r.apply(ctx, plan, held, false, &resp.State, resp.Identity, &resp.Diagnostics)
}

// apply brings the group from held to the planned operations, adding before
// removing, and confirms the result with a read. Whatever the read observed is
// written to state, so operations that were applied are never left outside
// Terraform's knowledge. creating marks a Create, whose state starts empty.
func (r *sitePermissionGroupResource) apply(ctx context.Context, plan sitePermissionGroupModel, held []SiteOperation, creating bool, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diagnostics *diag.Diagnostics) {
	groupID := plan.GroupID.ValueString()
	want, d := operationsFromSet(ctx, plan.Operations)
	diagnostics.Append(d...)
	if diagnostics.HasError() {
		return
	}
	stateIdentity := &sitePermissionGroupIdentity{GroupID: plan.GroupID}
	// The removal is a delta of operations the plan does not want, so it is
	// safe to send even when the add's outcome is unsettled. Only an add the
	// server settled as refused stops it.
	mutationErr := r.client.AddSitePermissionGroupOperations(ctx, groupID, difference(want, held))
	if mutationErr == nil || gqlclient.OutcomeMayBeAmbiguous(mutationErr) {
		if removeErr := r.client.RemoveSitePermissionGroupOperations(ctx, groupID, difference(held, want)); removeErr != nil {
			mutationErr = errors.Join(mutationErr, removeErr)
		}
	}
	actual, readErr := r.find(ctx, groupID)
	switch {
	case readErr == nil && actual != nil:
		observed, d := operationsSet(ctx, actual.Operations)
		diagnostics.Append(d...)
		diagnostics.Append(state.Set(ctx, &sitePermissionGroupModel{GroupID: plan.GroupID, Operations: observed})...)
		diagnostics.Append(identity.Set(ctx, stateIdentity)...)
		if sameOperations(actual.Operations, want) {
			return
		}
	case readErr == nil:
		// The read proves the group holds no site permission.
		state.RemoveResource(ctx)
	case creating && (mutationErr == nil || gqlclient.OutcomeMayBeAmbiguous(mutationErr)):
		// The operations may have been granted and nothing confirms either
		// way. Create checked that the group held none, so whatever it holds
		// later was granted here: record the group without operations for
		// the next refresh to settle. Null, because Terraform rejects unknown
		// values in an apply result.
		diagnostics.Append(state.Set(ctx, &sitePermissionGroupModel{GroupID: plan.GroupID, Operations: types.SetNull(types.ObjectType{AttrTypes: siteOperationAttributeTypes()})})...)
		diagnostics.Append(identity.Set(ctx, stateIdentity)...)
	}
	switch {
	case mutationErr != nil && !gqlclient.OutcomeMayBeAmbiguous(mutationErr):
		diagnostics.AddError("Unable to update Confluence site permissions", mutationErr.Error())
	case readErr != nil:
		diagnostics.AddError("Unable to confirm Confluence site permissions", fmt.Sprintf("%s; the confirming read failed: %s", errOrSucceeded(mutationErr), readErr))
	case actual == nil:
		diagnostics.AddError("Unable to confirm Confluence site permissions", fmt.Sprintf("%s; a read afterwards did not list group %s.", errOrSucceeded(mutationErr), groupID))
	default:
		diagnostics.AddError("Unable to confirm Confluence site permissions", fmt.Sprintf("%s; a read afterwards returned %s instead of %s.", errOrSucceeded(mutationErr), describeOperations(actual.Operations), describeOperations(want)))
	}
}

func (r *sitePermissionGroupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state sitePermissionGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	actual, err := r.find(ctx, state.GroupID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence site permissions", err.Error())
		return
	}
	if actual == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	observed, diagnostics := operationsSet(ctx, actual.Operations)
	resp.Diagnostics.Append(diagnostics...)
	state.Operations = observed
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &sitePermissionGroupIdentity{GroupID: state.GroupID})...)
}

func (r *sitePermissionGroupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state sitePermissionGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	groupID := state.GroupID.ValueString()
	current, err := r.find(ctx, groupID)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence site permissions", err.Error())
		return
	}
	if current == nil {
		return
	}
	mutationErr := r.client.RemoveSitePermissionGroupOperations(ctx, groupID, current.Operations)
	if mutationErr != nil && !gqlclient.OutcomeMayBeAmbiguous(mutationErr) {
		resp.Diagnostics.AddError("Unable to revoke Confluence site permissions", mutationErr.Error())
		return
	}
	actual, readErr := r.find(ctx, groupID)
	switch {
	case readErr != nil:
		resp.Diagnostics.AddError("Unable to confirm Confluence site permissions were revoked", fmt.Sprintf("%s; the confirming read failed: %s", errOrSucceeded(mutationErr), readErr))
	case actual != nil:
		resp.Diagnostics.AddError("Unable to confirm Confluence site permissions were revoked", fmt.Sprintf("%s; a read afterwards still listed %s for group %s.", errOrSucceeded(mutationErr), describeOperations(actual.Operations), groupID))
	}
}

func (r *sitePermissionGroupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importSingleKey(ctx, req, resp, "group_id", groupIDValidators,
		func(v types.String) sitePermissionGroupIdentity { return sitePermissionGroupIdentity{GroupID: v} },
		func(i sitePermissionGroupIdentity) types.String { return i.GroupID })
}

// find returns the group's site permissions, or nil when it holds none.
func (r *sitePermissionGroupResource) find(ctx context.Context, groupID string) (*SitePermissionGroup, error) {
	groups, err := r.client.GetSitePermissionGroups(ctx)
	if err != nil {
		return nil, err
	}
	var found *SitePermissionGroup
	for i := range groups {
		if groups[i].ID != groupID {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("the site permissions list group %s more than once", groupID)
		}
		found = &groups[i]
	}
	return found, nil
}

func operationsFromSet(ctx context.Context, set types.Set) ([]SiteOperation, diag.Diagnostics) {
	var models []siteOperationModel
	diagnostics := set.ElementsAs(ctx, &models, false)
	operations := make([]SiteOperation, 0, len(models))
	for _, m := range models {
		operations = append(operations, SiteOperation{Operation: m.Operation.ValueString(), TargetType: m.TargetType.ValueString()})
	}
	return operations, diagnostics
}

func operationsSet(ctx context.Context, operations []SiteOperation) (types.Set, diag.Diagnostics) {
	models := make([]siteOperationModel, 0, len(operations))
	for _, op := range operations {
		models = append(models, siteOperationModel{Operation: types.StringValue(op.Operation), TargetType: types.StringValue(op.TargetType)})
	}
	return types.SetValueFrom(ctx, types.ObjectType{AttrTypes: siteOperationAttributeTypes()}, models)
}

// difference returns the operations of a that are not in b.
func difference(a, b []SiteOperation) []SiteOperation {
	in := make(map[SiteOperation]bool, len(b))
	for _, op := range b {
		in[op] = true
	}
	var out []SiteOperation
	for _, op := range a {
		if !in[op] {
			out = append(out, op)
		}
	}
	return out
}

func sameOperations(a, b []SiteOperation) bool {
	return len(difference(a, b)) == 0 && len(difference(b, a)) == 0
}

func describeOperations(operations []SiteOperation) string {
	parts := make([]string, 0, len(operations))
	for _, op := range operations {
		parts = append(parts, op.Operation+" on "+op.TargetType)
	}
	sort.Strings(parts)
	if len(parts) == 0 {
		return "no operations"
	}
	return strings.Join(parts, ", ")
}
