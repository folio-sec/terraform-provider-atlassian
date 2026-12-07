package organization

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client"
	"github.com/folio-sec/terraform-provider-atlassian/internal/client/admin"
	organizationclient "github.com/folio-sec/terraform-provider-atlassian/internal/client/admin/organization"
	"github.com/folio-sec/terraform-provider-atlassian/internal/docs"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const organizationAdminRole = "atlassian/org-admin"

const (
	defaultOrganizationRolePollTimeout = 35 * time.Second
	defaultOrganizationRolePollInitial = 500 * time.Millisecond
	defaultOrganizationRolePollMaximum = 3 * time.Second
)

var _ resource.Resource = &userOrganizationRoleAssignmentResource{}
var _ resource.ResourceWithIdentity = &userOrganizationRoleAssignmentResource{}
var _ resource.ResourceWithImportState = &userOrganizationRoleAssignmentResource{}
var _ resource.ResourceWithValidateConfig = &userOrganizationRoleAssignmentResource{}

type organizationRoleAssignmentClient interface {
	AssignOrganizationRole(context.Context, string, string, string) error
	RevokeOrganizationRole(context.Context, string, string, string) error
	HasDirectOrganizationRole(context.Context, string, string, string, string) (bool, error)
}

type userOrganizationRoleAssignmentResource struct {
	client              organizationRoleAssignmentClient
	pollTimeout         time.Duration
	pollInitialInterval time.Duration
	pollMaximumInterval time.Duration
}

type userOrganizationRoleAssignmentResourceModel struct {
	ID             types.String `tfsdk:"id"`
	OrganizationID types.String `tfsdk:"organization_id"`
	DirectoryID    types.String `tfsdk:"directory_id"`
	AccountID      types.String `tfsdk:"account_id"`
	Role           types.String `tfsdk:"role"`
}

type userOrganizationRoleAssignmentResourceIdentityModel struct {
	OrganizationID types.String `tfsdk:"organization_id"`
	DirectoryID    types.String `tfsdk:"directory_id"`
	AccountID      types.String `tfsdk:"account_id"`
	Role           types.String `tfsdk:"role"`
}

func NewUserOrganizationRoleAssignmentResource() resource.Resource {
	return &userOrganizationRoleAssignmentResource{
		pollTimeout:         defaultOrganizationRolePollTimeout,
		pollInitialInterval: defaultOrganizationRolePollInitial,
		pollMaximumInterval: defaultOrganizationRolePollMaximum,
	}
}

func (r *userOrganizationRoleAssignmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_organization_user_organization_role_assignment"
}

func (r *userOrganizationRoleAssignmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	requiredReplace := func(description string, validators ...validator.String) schema.StringAttribute {
		return schema.StringAttribute{
			Description: description,
			Required:    true,
			Validators:  validators,
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.RequiresReplace(),
			},
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: docs.Description(
			"Assigns an organization-level role directly to an Atlassian organization user.",
			docs.Callout{Sigil: docs.Warning, Label: "Warning", Text: "`" + organizationAdminRole + "`" + ` grants full administrative access to the organization.
				Destroying this resource revokes the role, which can leave the organization without an administrator.`},
			docs.Callout{Sigil: docs.Warning, Label: "Note", Text: `This resource uses organization-level role assignment endpoints that the
				Atlassian Organization API marks as experimental. Atlassian may change or remove them without notice.`},
			docs.Callout{Sigil: docs.Warning, Label: "Note", Text: `Role assignments are eventually consistent. After assigning or revoking a
				role the provider polls the role assignment API for up to 35 seconds to confirm the result.`},
			docs.Callout{Sigil: docs.Info, Label: "Tip", Text: `A role that is already assigned directly cannot be created. Import the
				existing assignment instead; the error message reports the import identifier to use.`},
		),
		Attributes: map[string]schema.Attribute{
			"id":              schema.StringAttribute{Description: "Composite organization-level role assignment identifier.", Computed: true},
			"organization_id": requiredReplace("Atlassian organization ID used in the Organization API path.", organizationRoleAssignmentIdentifierValidators...),
			"directory_id":    requiredReplace("Directory ID used to read the user's current role assignments.", organizationRoleAssignmentIdentifierValidators...),
			"account_id":      requiredReplace("Opaque Atlassian account ID.", organizationRoleAssignmentIdentifierValidators...),
			"role":            requiredReplace("Atlassian organization-level role. Currently only atlassian/org-admin is supported.", organizationAdminRoleValidators...),
		},
	}
}

func (r *userOrganizationRoleAssignmentResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	requiredString := func(description string) identityschema.StringAttribute {
		return identityschema.StringAttribute{Description: description, RequiredForImport: true}
	}
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"organization_id": requiredString("Atlassian organization ID used in the Organization API path."),
			"directory_id":    requiredString("Directory ID used to read the user's current role assignments."),
			"account_id":      requiredString("Opaque Atlassian account ID."),
			"role":            requiredString("Atlassian organization-level role."),
		},
	}
}

func (r *userOrganizationRoleAssignmentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	atlassianClient, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *client.Client, got %T", req.ProviderData))
		return
	}
	if atlassianClient.Organization == nil {
		resp.Diagnostics.AddError("Admin API is not configured", "Set admin_api_key or ATLASSIAN_ADMIN_API_KEY to use organization resources.")
		return
	}
	r.client = atlassianClient.Organization
}

func (r *userOrganizationRoleAssignmentResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config userOrganizationRoleAssignmentResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(validateUserOrganizationRoleAssignment(ctx, config.OrganizationID, config.DirectoryID, config.AccountID, config.Role)...)
}

// These lists are the single definition of each attribute's rules.
var (
	organizationRoleAssignmentIdentifierValidators = []validator.String{validation.NonBlank}
	// OneOf already excludes a blank value. Only the organization admin role
	// is granted through these endpoints.
	organizationAdminRoleValidators = []validator.String{stringvalidator.OneOf(organizationAdminRole)}
)

// validateUserOrganizationRoleAssignment applies the schema's own attribute
// validators to values Terraform does not validate for us.
func validateUserOrganizationRoleAssignment(ctx context.Context, organizationID, directoryID, accountID, role types.String) diag.Diagnostics {
	return runIdentityStringValidators(ctx,
		identityStringValidators{"organization_id", organizationID, organizationRoleAssignmentIdentifierValidators},
		identityStringValidators{"directory_id", directoryID, organizationRoleAssignmentIdentifierValidators},
		identityStringValidators{"account_id", accountID, organizationRoleAssignmentIdentifierValidators},
		identityStringValidators{"role", role, organizationAdminRoleValidators},
	)
}

func (r *userOrganizationRoleAssignmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan userOrganizationRoleAssignmentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The assign endpoint is an upsert, so check for an existing assignment
	// first. Without this check Terraform would adopt a role it did not grant
	// and revoke it on destroy.
	present, err := r.client.HasDirectOrganizationRole(ctx, plan.OrganizationID.ValueString(), plan.DirectoryID.ValueString(), plan.AccountID.ValueString(), plan.Role.ValueString())
	switch {
	case err != nil && !hasHTTPStatus(err, http.StatusNotFound):
		resp.Diagnostics.AddError("Unable to check for an existing organization-level role assignment", err.Error())
		return
	case present:
		resp.Diagnostics.Append(existingOrganizationRoleAssignmentError(plan))
		return
	}

	mutationErr := r.client.AssignOrganizationRole(ctx, plan.OrganizationID.ValueString(), plan.AccountID.ValueString(), plan.Role.ValueString())
	if mutationErr != nil {
		// A conflict means the role is already assigned, which the existence
		// check above raced with rather than an ambiguous outcome to verify.
		if hasHTTPStatus(mutationErr, http.StatusConflict) {
			resp.Diagnostics.Append(existingOrganizationRoleAssignmentError(plan))
			return
		}
		if !mutationOutcomeMayBeAmbiguous(mutationErr) {
			resp.Diagnostics.AddError("Unable to assign organization-level role", mutationErr.Error())
			return
		}
	}

	// The assignment request has been sent, so record state before verifying it.
	// Terraform persists the response state even alongside error diagnostics and
	// marks the resource tainted, which keeps a possibly granted role tracked
	// instead of leaving it behind with nothing in state.
	plan.ID = types.StringValue(userOrganizationRoleAssignmentID(plan))
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, userOrganizationRoleAssignmentIdentity(plan))...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.waitForDirectRole(ctx, plan, true); err != nil {
		if mutationErr != nil {
			resp.Diagnostics.AddError("Unable to verify organization-level role assignment", fmt.Sprintf("The assignment response was ambiguous (%s), and the resulting state could not be verified: %s", mutationErr, err))
		} else {
			resp.Diagnostics.AddError("Unable to verify organization-level role assignment", err.Error())
		}
		return
	}
}

func (r *userOrganizationRoleAssignmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state userOrganizationRoleAssignmentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	present, err := r.client.HasDirectOrganizationRole(ctx, state.OrganizationID.ValueString(), state.DirectoryID.ValueString(), state.AccountID.ValueString(), state.Role.ValueString())
	switch {
	case hasHTTPStatus(err, http.StatusNotFound):
		resp.State.RemoveResource(ctx)
	case err != nil:
		resp.Diagnostics.AddError("Unable to read organization-level role assignment", err.Error())
	case !present:
		resp.State.RemoveResource(ctx)
	default:
		resp.Diagnostics.Append(resp.Identity.Set(ctx, userOrganizationRoleAssignmentIdentity(state))...)
	}
}

func (r *userOrganizationRoleAssignmentResource) Update(context.Context, resource.UpdateRequest, *resource.UpdateResponse) {
	// All configurable attributes require replacement.
}

func (r *userOrganizationRoleAssignmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state userOrganizationRoleAssignmentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	mutationErr := r.client.RevokeOrganizationRole(ctx, state.OrganizationID.ValueString(), state.AccountID.ValueString(), state.Role.ValueString())
	if mutationErr != nil && !hasHTTPStatus(mutationErr, http.StatusNotFound) && !mutationOutcomeMayBeAmbiguous(mutationErr) {
		resp.Diagnostics.AddError("Unable to revoke organization-level role", mutationErr.Error())
		return
	}
	if err := r.waitForDirectRole(ctx, state, false); err != nil {
		if mutationErr != nil {
			resp.Diagnostics.AddError("Unable to verify organization-level role revocation", fmt.Sprintf("The revocation response was ambiguous (%s), and the resulting state could not be verified: %s", mutationErr, err))
		} else {
			resp.Diagnostics.AddError("Unable to verify organization-level role revocation", err.Error())
		}
	}
}

func (r *userOrganizationRoleAssignmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	identity, ok := userOrganizationRoleAssignmentImportIdentity(ctx, req, resp)
	if !ok {
		return
	}
	resp.Diagnostics.Append(validateUserOrganizationRoleAssignment(ctx, identity.OrganizationID, identity.DirectoryID, identity.AccountID, identity.Role)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state := userOrganizationRoleAssignmentResourceModel{
		OrganizationID: identity.OrganizationID,
		DirectoryID:    identity.DirectoryID,
		AccountID:      identity.AccountID,
		Role:           identity.Role,
	}
	state.ID = types.StringValue(userOrganizationRoleAssignmentID(state))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &identity)...)
}

func userOrganizationRoleAssignmentImportIdentity(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) (userOrganizationRoleAssignmentResourceIdentityModel, bool) {
	if req.ID != "" {
		identity, err := parseUserOrganizationRoleAssignmentImportID(req.ID)
		if err != nil {
			resp.Diagnostics.AddError("Invalid import identifier", err.Error())
			return userOrganizationRoleAssignmentResourceIdentityModel{}, false
		}
		return identity, true
	}
	if req.Identity == nil {
		resp.Diagnostics.AddError("Invalid import identifier", "Expected either a string ID or a resource identity.")
		return userOrganizationRoleAssignmentResourceIdentityModel{}, false
	}
	var identity userOrganizationRoleAssignmentResourceIdentityModel
	resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
	if resp.Diagnostics.HasError() {
		return userOrganizationRoleAssignmentResourceIdentityModel{}, false
	}
	return identity, true
}

func (r *userOrganizationRoleAssignmentResource) waitForDirectRole(ctx context.Context, model userOrganizationRoleAssignmentResourceModel, wantPresent bool) error {
	pollTimeout := r.pollTimeout
	if pollTimeout <= 0 {
		pollTimeout = defaultOrganizationRolePollTimeout
	}
	interval := r.pollInitialInterval
	if interval <= 0 {
		interval = defaultOrganizationRolePollInitial
	}
	maximumInterval := r.pollMaximumInterval
	if maximumInterval <= 0 {
		maximumInterval = defaultOrganizationRolePollMaximum
	}

	pollCtx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	var lastErr error
	for {
		present, err := r.client.HasDirectOrganizationRole(pollCtx, model.OrganizationID.ValueString(), model.DirectoryID.ValueString(), model.AccountID.ValueString(), model.Role.ValueString())
		if err == nil {
			lastErr = nil
			if present == wantPresent {
				return nil
			}
		} else {
			lastErr = err
			var httpErr *admin.HTTPError
			if !wantPresent && errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
				return nil
			}
			if !readOutcomeMayBeTransient(err) {
				return fmt.Errorf("check direct organization role state: %w", err)
			}
		}

		timer := time.NewTimer(interval)
		select {
		case <-pollCtx.Done():
			timer.Stop()
			if lastErr != nil {
				return fmt.Errorf("timed out after %s waiting for direct role state: %w", pollTimeout, lastErr)
			}
			return fmt.Errorf("timed out after %s waiting for direct role to become %s", pollTimeout, map[bool]string{true: "present", false: "absent"}[wantPresent])
		case <-timer.C:
		}

		if interval < maximumInterval {
			interval *= 2
			if interval > maximumInterval {
				interval = maximumInterval
			}
		}
	}
}

func readOutcomeMayBeTransient(err error) bool {
	var httpErr *admin.HTTPError
	if !errors.As(err, &httpErr) {
		return true
	}
	return httpErr.StatusCode == http.StatusTooManyRequests || httpErr.StatusCode >= http.StatusInternalServerError
}

func existingOrganizationRoleAssignmentError(model userOrganizationRoleAssignmentResourceModel) diag.Diagnostic {
	return diag.NewErrorDiagnostic(
		"Organization-level role is already assigned",
		fmt.Sprintf("%s is already assigned directly to account %s. To manage the existing assignment with Terraform it needs to be imported into the state, for example:\n\n  terraform import <resource address> %q",
			model.Role.ValueString(), model.AccountID.ValueString(), userOrganizationRoleAssignmentID(model)),
	)
}

func hasHTTPStatus(err error, statusCode int) bool {
	var httpErr *admin.HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == statusCode
}

func parseUserOrganizationRoleAssignmentImportID(id string) (userOrganizationRoleAssignmentResourceIdentityModel, error) {
	parts := strings.Split(id, ",")
	if len(parts) != 4 {
		return userOrganizationRoleAssignmentResourceIdentityModel{}, errors.New("expected organization_id,directory_id,account_id,role")
	}
	for index := range parts {
		parts[index] = strings.TrimSpace(parts[index])
		if parts[index] == "" {
			return userOrganizationRoleAssignmentResourceIdentityModel{}, fmt.Errorf("import identifier component %d must not be empty", index+1)
		}
	}
	return userOrganizationRoleAssignmentResourceIdentityModel{
		OrganizationID: types.StringValue(parts[0]),
		DirectoryID:    types.StringValue(parts[1]),
		AccountID:      types.StringValue(parts[2]),
		Role:           types.StringValue(parts[3]),
	}, nil
}

func userOrganizationRoleAssignmentIdentity(model userOrganizationRoleAssignmentResourceModel) *userOrganizationRoleAssignmentResourceIdentityModel {
	return &userOrganizationRoleAssignmentResourceIdentityModel{
		OrganizationID: model.OrganizationID,
		DirectoryID:    model.DirectoryID,
		AccountID:      model.AccountID,
		Role:           model.Role,
	}
}

func userOrganizationRoleAssignmentID(model userOrganizationRoleAssignmentResourceModel) string {
	return strings.Join([]string{
		model.OrganizationID.ValueString(),
		model.DirectoryID.ValueString(),
		model.AccountID.ValueString(),
		model.Role.ValueString(),
	}, ",")
}

var _ organizationRoleAssignmentClient = (*organizationclient.Service)(nil)
