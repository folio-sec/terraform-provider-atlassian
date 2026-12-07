package space

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client"
	"github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence"
	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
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
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

var _ resource.Resource = &roleAssignmentsResource{}
var _ resource.ResourceWithIdentity = &roleAssignmentsResource{}
var _ resource.ResourceWithImportState = &roleAssignmentsResource{}
var _ resource.ResourceWithValidateConfig = &roleAssignmentsResource{}

type roleAssignmentsService interface {
	GetSpaceRoleAssignments(context.Context, string, *Principal) ([]SpaceRoleAssignment, error)
	GetSpacePermissionsAssignments(context.Context, string) ([]PermissionAssignment, error)
	SetSpaceRoleAssignment(context.Context, string, Principal, *string) error
}

type roleAssignmentsResource struct{ client roleAssignmentsService }

type roleAssignmentsState struct {
	ID          types.String `tfsdk:"id"`
	SpaceID     types.String `tfsdk:"space_id"`
	Assignments types.Set    `tfsdk:"assignments"`
}

type roleAssignmentsElement struct {
	Principal types.Object `tfsdk:"principal"`
	RoleID    types.String `tfsdk:"role_id"`
}

type roleAssignmentsIdentity struct {
	SpaceID types.String `tfsdk:"space_id"`
}

// NewRoleAssignmentsResource returns the authoritative, space-scoped set of
// Confluence space role assignments.
func NewRoleAssignmentsResource() resource.Resource { return &roleAssignmentsResource{} }

func (r *roleAssignmentsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_space_role_assignments"
}

func (r *roleAssignmentsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the complete set of Confluence space role assignments for one space. " +
			"Every `USER`, `GROUP` and `ACCESS_CLASS` assignment the space holds that is not in `assignments` is removed, " +
			"so assignments added outside Terraform show as drift and the next apply removes them. " +
			"Do not manage the same space with `atlassian_confluence_space_role_assignment` as well.\n\n" +
			"~> **Keep the provider's own path into the space.** A credential that reaches the space only through an assignment, " +
			"such as a service account that is a product admin and enters through `ACCESS_CLASS` `all-product-admins`, " +
			"can lose access when that assignment is removed. Confluence then answers as if the space did not exist: " +
			"the next refresh drops the resource from state with a warning, the apply after it fails when it tries to create the resource again, " +
			"and an administrator has to restore access.\n\n" +
			"When the spaces come from `atlassian_confluence_spaces`, a space the credential cannot view is not listed and so is not managed. " +
			"Personal spaces created with no default access that reaches the credential are one such case.\n\n" +
			"**The first apply removes every assignment the space holds that is not listed**, and its plan shows only the configured set. " +
			"To see those removals in a plan first, import the space and run a plan. Destroying it removes it from state only and leaves every assignment in place, " +
			"because removing them all would leave the space without an administrator. " +
			"Custom access, which grants individual permissions without a role, is not managed and is not removed; " +
			"an assignment is refused for a `USER` or `GROUP` that has Custom access. Read it with `atlassian_confluence_space_permission_assignments`.\n\n" +
			"## Required OAuth scopes\n\n" +
			"- `read:space:confluence`\n" +
			"- `read:space.permission:confluence`\n" +
			"- `write:space.permission:confluence`\n",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "Numeric-string ID of the space.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"space_id": schema.StringAttribute{
				Description:   "Numeric-string ID of the space.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    assignmentSpaceIDValidators,
			},
			"assignments": schema.SetNestedAttribute{
				Description: "Every role assignment the space must hold. A principal may appear at most once.",
				Required:    true,
				Validators:  []validator.Set{setvalidator.SizeAtLeast(1)},
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"principal": schema.SingleNestedAttribute{
						Description: "Principal that receives the role.", Required: true,
						Attributes: map[string]schema.Attribute{
							"principal_type": schema.StringAttribute{
								Description: "Principal type: USER, GROUP or ACCESS_CLASS.", Required: true,
								Validators: []validator.String{stringvalidator.OneOf("USER", "GROUP", "ACCESS_CLASS")},
							},
							"principal_id": schema.StringAttribute{
								Description: "Atlassian account ID, group ID, or access class such as `all-licensed-users` or `all-product-admins`.", Required: true,
								Validators: assignmentPrincipalIDValidators,
							},
						},
					},
					"role_id": schema.StringAttribute{Description: "Tenant-specific space role ID.", Required: true, Validators: assignmentRoleIDValidators},
				}},
			},
		},
	}
}

func (r *roleAssignmentsResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"space_id": identityschema.StringAttribute{Description: "Numeric-string ID of the space.", RequiredForImport: true},
	}}
}

func (r *roleAssignmentsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	atlassianClient, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *client.Client, got %T", req.ProviderData))
		return
	}
	if atlassianClient.Confluence == nil {
		resp.Diagnostics.AddError("Confluence is not configured", "Set site_url plus basic_auth or service_account to use Confluence resources.")
		return
	}
	r.client = NewService(atlassianClient.Confluence)
}

func (r *roleAssignmentsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config roleAssignmentsState
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || config.Assignments.IsNull() || config.Assignments.IsUnknown() {
		return
	}
	// Unknown members are skipped: a principal that is not yet known cannot be
	// compared, and apply checks the final set again.
	_, diagnostics := desiredAssignments(ctx, config.Assignments, true)
	resp.Diagnostics.Append(diagnostics...)
}

func (r *roleAssignmentsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan roleAssignmentsState
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, plan, &resp.State, resp.Identity, &resp.Diagnostics, "create")
}

func (r *roleAssignmentsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan roleAssignmentsState
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apply(ctx, plan, &resp.State, resp.Identity, &resp.Diagnostics, "update")
}

// apply reconciles the space against the plan, starting from a fresh read
// rather than prior state, so assignments added outside Terraform since the
// last refresh are removed too.
func (r *roleAssignmentsResource) apply(ctx context.Context, plan roleAssignmentsState, state, identity valueSetter, diagnostics *diag.Diagnostics, verb string) {
	summary := "Unable to " + verb + " Confluence space role assignments"
	desired, diags := desiredAssignments(ctx, plan.Assignments, false)
	diagnostics.Append(diags...)
	if diagnostics.HasError() {
		return
	}
	spaceID := plan.SpaceID.ValueString()
	observed, sent, err := r.reconcile(ctx, spaceID, desired)
	if !sent {
		if err != nil {
			diagnostics.AddError(summary, err.Error())
		}
		if err == nil {
			r.saveState(ctx, plan, state, identity, diagnostics)
		}
		return
	}
	// Once a request has been sent the space may have changed, so state must
	// record the space even when the outcome is an error. An observed set
	// replaces the plan so the difference shows as drift; without one the plan
	// is written and the next refresh corrects it.
	if observed != nil {
		value, diags := assignmentsValue(ctx, observed)
		diagnostics.Append(diags...)
		plan.Assignments = value
	}
	r.saveState(ctx, plan, state, identity, diagnostics)
	if err != nil {
		diagnostics.AddError(summary, err.Error())
	}
}

// valueSetter is the part of tfsdk.State and tfsdk.ResourceIdentity that
// Create and Update share.
type valueSetter interface {
	Set(context.Context, any) diag.Diagnostics
}

func (r *roleAssignmentsResource) saveState(ctx context.Context, plan roleAssignmentsState, state, identity valueSetter, diagnostics *diag.Diagnostics) {
	plan.ID = plan.SpaceID
	diagnostics.Append(state.Set(ctx, &plan)...)
	diagnostics.Append(identity.Set(ctx, &roleAssignmentsIdentity{SpaceID: plan.SpaceID})...)
}

// reconcile makes the space hold exactly the desired assignments. Each change
// is its own single-entry request, the shape the singular assignment resource
// already uses; whether a multi-entry request is applied atomically has not
// been measured. Assignments and role changes run before removals, and
// access-class removals run last, so a failure part-way leaves unwanted
// assignments in place rather than removing access the configuration keeps,
// or the credential's own path into the space before the rest is done.
//
// As in the singular resource, a request whose outcome is ambiguous is judged
// by the read that follows: the remaining changes are still sent, and the
// apply succeeds if the space ends up holding the desired set. A definite
// refusal stops further requests.
//
// It reports the set to record in state, whether any request may have changed
// the space, and the error. When the read after the requests fails, the set
// read before them is reported, so the remaining difference shows as drift
// instead of an unconfirmed outcome being recorded. The reported set is nil
// only when there is no read to record; a read that returned no assignments is
// reported as an empty, non-nil set.
func (r *roleAssignmentsResource) reconcile(ctx context.Context, spaceID string, desired map[Principal]string) ([]SpaceRoleAssignment, bool, error) {
	current, err := r.client.GetSpaceRoleAssignments(ctx, spaceID, nil)
	if err != nil {
		return nil, false, fmt.Errorf("read role assignments: %w", err)
	}
	currentRoles, err := assignmentMap(current)
	if err != nil {
		return nil, false, err
	}
	additions, changes, removals := planAssignmentChanges(desired, currentRoles)
	if err := r.refuseCustomAccess(ctx, spaceID, additions); err != nil {
		return nil, false, err
	}
	if len(changes) == 0 && len(removals) == 0 {
		return observation(current), false, nil
	}

	outcome := r.sendAssignmentChanges(ctx, spaceID, desired, changes, removals)
	if !outcome.sent {
		return nil, false, outcome.refusal
	}
	observed, readErr := r.client.GetSpaceRoleAssignments(ctx, spaceID, nil)
	var observedRoles map[Principal]string
	if readErr == nil {
		observedRoles, readErr = assignmentMap(observed)
	}
	if readErr != nil {
		return observation(current), true, errors.Join(append(outcome.errors(), fmt.Errorf("verify role assignments: %w", readErr))...)
	}
	diff := describeAssignmentDiff(desired, observedRoles)
	if diff == "" && outcome.refusal == nil {
		return observation(observed), true, nil
	}
	errs := outcome.errors()
	if diff != "" {
		errs = append(errs, fmt.Errorf("the space does not hold the requested assignments: %s", diff))
	}
	return observation(observed), true, errors.Join(errs...)
}

// observation marks rows as the result of a successful read. The paginated
// read returns nil for zero rows, which apply would otherwise take for a read
// that did not happen.
func observation(rows []SpaceRoleAssignment) []SpaceRoleAssignment {
	if rows == nil {
		return []SpaceRoleAssignment{}
	}
	return rows
}

// planAssignmentChanges lists, in request order, the principals that gain a
// role (additions), every principal whose role must be set (additions plus
// role changes), and the principals whose assignment must be removed.
func planAssignmentChanges(desired, current map[Principal]string) (additions, changes, removals []Principal) {
	for _, principal := range sortedPrincipals(desired) {
		role, exists := current[principal]
		switch {
		case !exists:
			additions = append(additions, principal)
			changes = append(changes, principal)
		case role != desired[principal]:
			changes = append(changes, principal)
		}
	}
	for _, principal := range sortedPrincipals(current) {
		if _, keep := desired[principal]; !keep {
			removals = append(removals, principal)
		}
	}
	return additions, changes, removals
}

type sendOutcome struct {
	// sent reports whether any request may have changed the space.
	sent bool
	// ambiguous holds failures that may have been applied.
	ambiguous []error
	// refusal is the definite failure that stopped further requests.
	refusal error
}

func (o sendOutcome) errors() []error {
	errs := append([]error(nil), o.ambiguous...)
	if o.refusal != nil {
		errs = append(errs, o.refusal)
	}
	return errs
}

// sendAssignmentChanges sends the role changes and then the removals. It
// continues past a failure whose outcome is ambiguous and stops at a definite
// one.
func (r *roleAssignmentsResource) sendAssignmentChanges(ctx context.Context, spaceID string, desired map[Principal]string, changes, removals []Principal) sendOutcome {
	var outcome sendOutcome
	send := func(verb string, principal Principal, roleID *string) bool {
		err := r.client.SetSpaceRoleAssignment(ctx, spaceID, principal, roleID)
		switch {
		case err == nil:
			outcome.sent = true
		case mutationOutcomeMayBeAmbiguous(err):
			outcome.sent = true
			outcome.ambiguous = append(outcome.ambiguous, fmt.Errorf("%s %s %s: %w", verb, principal.Type, principal.ID, err))
		default:
			outcome.refusal = fmt.Errorf("%s %s %s: %w", verb, principal.Type, principal.ID, err)
			return false
		}
		return true
	}
	for _, principal := range changes {
		role := desired[principal]
		if !send("assign", principal, &role) {
			return outcome
		}
	}
	for _, principal := range removals {
		if !send("remove", principal, nil) {
			return outcome
		}
	}
	return outcome
}

// refuseCustomAccess applies the singular resource's rule: a role is not added
// for a principal that holds individual permissions without one. Access
// classes are skipped because the permissions read names them differently
// (for example ALL_LICENSED_USERS for all-licensed-users), and the permission
// read is made only when a user or group is added, because it is the slowest
// read this resource makes.
func (r *roleAssignmentsResource) refuseCustomAccess(ctx context.Context, spaceID string, additions []Principal) error {
	var checked []Principal
	for _, principal := range additions {
		if principal.Type == "USER" || principal.Type == "GROUP" {
			checked = append(checked, principal)
		}
	}
	if len(checked) == 0 {
		return nil
	}
	permissions, err := r.client.GetSpacePermissionsAssignments(ctx, spaceID)
	if err != nil {
		return fmt.Errorf("check existing Custom access: %w", err)
	}
	for _, principal := range checked {
		if len(permissionMapFor(permissions, principal)) > 0 {
			return fmt.Errorf("%s %s has individual permissions and no role; remove or transition that Custom access explicitly before assigning a role", principal.Type, principal.ID)
		}
	}
	return nil
}

func (r *roleAssignmentsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state roleAssignmentsState
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	rows, err := r.client.GetSpaceRoleAssignments(ctx, state.SpaceID.ValueString(), nil)
	if err == nil {
		_, err = assignmentMap(rows)
	}
	if err != nil {
		// Confluence answers 404 both for a deleted space and for a caller that
		// cannot view it. The singular resource reports a 404 as an error; this
		// one drops the resource, because a scheduled apply over a changing set
		// of spaces would otherwise stop at every deleted space. Dropping is
		// safe either way: Delete changes nothing on the server, and the Create
		// that a missing resource plans reads the space again and fails if
		// access is the problem. The warning keeps the lost-access case visible.
		if confluence.IsNotFound(err) {
			resp.Diagnostics.AddWarning("Confluence space role assignments no longer readable",
				fmt.Sprintf("Confluence answered 404 for space %s, so the resource was removed from state. Either the space was deleted, or the provider's credential can no longer view it, for example because the assignment it reached the space through was removed.", state.SpaceID.ValueString()))
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to read Confluence space role assignments", err.Error())
		return
	}
	value, diagnostics := assignmentsValue(ctx, rows)
	resp.Diagnostics.Append(diagnostics...)
	state.ID = state.SpaceID
	state.Assignments = value
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &roleAssignmentsIdentity{SpaceID: state.SpaceID})...)
}

// Delete leaves the space unchanged. Removing every assignment would also
// remove the owner's and administrators' roles, and the provider's own path
// into the space, which is never what dropping this resource from a
// configuration intends.
func (r *roleAssignmentsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *roleAssignmentsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var id string
	switch {
	case req.ID != "":
		id = strings.TrimSpace(req.ID)
	case req.Identity != nil:
		var identity roleAssignmentsIdentity
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		id = strings.TrimSpace(identity.SpaceID.ValueString())
	default:
		resp.Diagnostics.AddError("Invalid import identifier", "Expected either a string ID or a resource identity.")
		return
	}
	resp.Diagnostics.Append(validation.RunString(ctx, path.Root("space_id"), types.StringValue(id), assignmentSpaceIDValidators)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("space_id"), id)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &roleAssignmentsIdentity{SpaceID: types.StringValue(id)})...)
}

// desiredAssignments converts the configured set to one role per principal.
// With skipUnknown, elements and values that are not yet known are ignored;
// otherwise they are an error, because apply must know every principal it
// keeps. Elements are read as objects first, because a whole element can be
// unknown during validation and a plain struct cannot hold that.
func desiredAssignments(ctx context.Context, set types.Set, skipUnknown bool) (map[Principal]string, diag.Diagnostics) {
	var diagnostics diag.Diagnostics
	unknown := func() {
		if !skipUnknown {
			diagnostics.AddAttributeError(path.Root("assignments"), "Unknown assignment", "Every principal and role_id must be known during apply.")
		}
	}
	desired := map[Principal]string{}
	for _, value := range set.Elements() {
		object, ok := value.(types.Object)
		if !ok {
			diagnostics.AddAttributeError(path.Root("assignments"), "Unexpected assignment value", fmt.Sprintf("Expected an object, got %T.", value))
			continue
		}
		if object.IsUnknown() || object.IsNull() {
			unknown()
			continue
		}
		var element roleAssignmentsElement
		diagnostics.Append(object.As(ctx, &element, basetypes.ObjectAsOptions{})...)
		if element.Principal.IsUnknown() || element.Principal.IsNull() {
			unknown()
			continue
		}
		var principal principalResourceModel
		diagnostics.Append(element.Principal.As(ctx, &principal, basetypes.ObjectAsOptions{})...)
		if !knownString(principal.PrincipalType) || !knownString(principal.PrincipalID) || !knownString(element.RoleID) {
			unknown()
			continue
		}
		key := Principal{Type: principal.PrincipalType.ValueString(), ID: principal.PrincipalID.ValueString()}
		if previous, duplicate := desired[key]; duplicate {
			diagnostics.AddAttributeError(path.Root("assignments"), "Duplicate principal",
				fmt.Sprintf("%s %s is assigned both %s and %s. A principal holds at most one role per space.", key.Type, key.ID, previous, element.RoleID.ValueString()))
			continue
		}
		desired[key] = element.RoleID.ValueString()
	}
	return desired, diagnostics
}

func assignmentsValue(ctx context.Context, rows []SpaceRoleAssignment) (types.Set, diag.Diagnostics) {
	var diagnostics diag.Diagnostics
	elementType := types.ObjectType{AttrTypes: roleAssignmentAttributeTypes()}
	elements := make([]attr.Value, 0, len(rows))
	for _, row := range rows {
		principal, diags := principalValue(ctx, row.Principal)
		diagnostics.Append(diags...)
		element, diags := types.ObjectValue(roleAssignmentAttributeTypes(), map[string]attr.Value{
			"principal": principal, "role_id": types.StringValue(row.RoleID),
		})
		diagnostics.Append(diags...)
		elements = append(elements, element)
	}
	value, diags := types.SetValue(elementType, elements)
	diagnostics.Append(diags...)
	return value, diagnostics
}

// assignmentMap indexes the assignments by principal. A principal holds at
// most one role per space, so a response listing one twice is reported rather
// than collapsed, as the singular resource does.
func assignmentMap(rows []SpaceRoleAssignment) (map[Principal]string, error) {
	result := make(map[Principal]string, len(rows))
	for _, row := range rows {
		if _, duplicate := result[row.Principal]; duplicate {
			return nil, fmt.Errorf("API returned more than one role assignment for %s %s", row.Principal.Type, row.Principal.ID)
		}
		result[row.Principal] = row.RoleID
	}
	return result, nil
}

// principalTypeOrder puts access classes last. An access class is the path a
// product-admin credential typically reaches the space through, so removing
// it last lets every other request in the same apply go through first.
var principalTypeOrder = map[string]int{"USER": 0, "GROUP": 1, "ACCESS_CLASS": 2}

func sortedPrincipals(roles map[Principal]string) []Principal {
	principals := make([]Principal, 0, len(roles))
	for principal := range roles {
		principals = append(principals, principal)
	}
	sort.Slice(principals, func(i, j int) bool {
		if principals[i].Type != principals[j].Type {
			left, right := principalTypeOrder[principals[i].Type], principalTypeOrder[principals[j].Type]
			if left != right {
				return left < right
			}
			return principals[i].Type < principals[j].Type
		}
		return principals[i].ID < principals[j].ID
	})
	return principals
}

func describeAssignmentDiff(desired, observed map[Principal]string) string {
	var parts []string
	for _, principal := range sortedPrincipals(desired) {
		if role, ok := observed[principal]; !ok {
			parts = append(parts, fmt.Sprintf("%s %s is missing", principal.Type, principal.ID))
		} else if role != desired[principal] {
			parts = append(parts, fmt.Sprintf("%s %s holds %s instead of %s", principal.Type, principal.ID, role, desired[principal]))
		}
	}
	for _, principal := range sortedPrincipals(observed) {
		if _, ok := desired[principal]; !ok {
			parts = append(parts, fmt.Sprintf("%s %s is still assigned %s", principal.Type, principal.ID, observed[principal]))
		}
	}
	return strings.Join(parts, "; ")
}
