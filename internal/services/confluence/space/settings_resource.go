package space

import (
	"context"
	"fmt"
	"strings"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client"
	"github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence"
	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// spaceContentModes is the SpaceSettingsUpdate.contentMode enum.
var spaceContentModes = []string{"standard", "compact"}

var _ resource.Resource = &spaceSettingsResource{}
var _ resource.ResourceWithIdentity = &spaceSettingsResource{}
var _ resource.ResourceWithImportState = &spaceSettingsResource{}

type spaceSettingsResource struct{ client *Service }

type spaceSettingsResourceModel struct {
	SpaceKey             types.String `tfsdk:"space_key"`
	RouteOverrideEnabled types.Bool   `tfsdk:"route_override_enabled"`
	ContentMode          types.String `tfsdk:"content_mode"`
}

type spaceSettingsIdentity struct {
	SpaceKey types.String `tfsdk:"space_key"`
}

// NewSettingsResource returns the Confluence space settings resource.
func NewSettingsResource() resource.Resource { return &spaceSettingsResource{} }

func (r *spaceSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_space_settings"
}

func (r *spaceSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the settings of an existing Confluence space through the v1 space settings API.\n\n" +
			"Confluence resets a setting that an update omits, so the provider sends every setting on each update and fills the ones left out of the configuration with their current values. " +
			"Confluence has no operation that resets space settings, so destroying this resource only removes it from Terraform state and leaves the settings as they are.\n\n" +
			"## Required OAuth scopes\n\n- `read:confluence-space.summary`\n- `write:confluence-space`\n",
		Attributes: map[string]schema.Attribute{
			"space_key": schema.StringAttribute{
				Description:   "Key of the space whose settings are managed.",
				Required:      true,
				Validators:    []validator.String{validation.NonBlank},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"route_override_enabled": schema.BoolAttribute{
				Description:   "Whether an app-provided space theme may display a page other than the space homepage at the root URL of the space.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"content_mode": schema.StringAttribute{
				Description:   "Content rendering mode of the space: `standard` or `compact`. Null when Confluence does not return a value.",
				Optional:      true,
				Computed:      true,
				Validators:    []validator.String{stringvalidator.OneOf(spaceContentModes...)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *spaceSettingsResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"space_key": identityschema.StringAttribute{Description: "Key of the space.", RequiredForImport: true},
	}}
}

func (r *spaceSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *spaceSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan, req.Config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *spaceSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan, req.Config, &resp.State, resp.Identity, &resp.Diagnostics)
}

// write runs apply for Create and Update, which differ only in their
// request and response types.
func (r *spaceSettingsResource) write(ctx context.Context, planIn tfsdk.Plan, configIn tfsdk.Config, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diagnostics *diag.Diagnostics) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(diagnostics)
		return
	}
	var plan, config spaceSettingsResourceModel
	diagnostics.Append(planIn.Get(ctx, &plan)...)
	diagnostics.Append(configIn.Get(ctx, &config)...)
	if diagnostics.HasError() {
		return
	}
	next, applyDiagnostics := r.apply(ctx, plan, config)
	diagnostics.Append(applyDiagnostics...)
	if diagnostics.HasError() {
		return
	}
	diagnostics.Append(state.Set(ctx, &next)...)
	diagnostics.Append(identity.Set(ctx, &spaceSettingsIdentity{SpaceKey: next.SpaceKey})...)
}

// apply sends the configured settings and returns what a read shows
// afterwards. Create and Update share it because the API has one write
// operation for both. config tells configured settings apart from planned
// values that UseStateForUnknown carried over from state.
func (r *spaceSettingsResource) apply(ctx context.Context, plan, config spaceSettingsResourceModel) (spaceSettingsResourceModel, diag.Diagnostics) {
	var diagnostics diag.Diagnostics
	if r.client == nil {
		providerdata.AddNotConfiguredError(&diagnostics)
		return spaceSettingsResourceModel{}, diagnostics
	}
	spaceKey := plan.SpaceKey.ValueString()
	// updateSpaceSettings resets a setting the request omits: a live update
	// that sent only contentMode on 2026-12-07 turned routeOverrideEnabled
	// from true to false. Every setting is therefore sent, and those the
	// configuration leaves out are filled from a read taken just before.
	before, err := r.client.GetSpaceSettings(ctx, spaceKey)
	if err != nil {
		diagnostics.AddError("Unable to read Confluence space settings", err.Error())
		return spaceSettingsResourceModel{}, diagnostics
	}
	// An unconfigured setting whose value was carried over from state has
	// been promised in the plan. If another editor changed it after the
	// refresh, sending the read value would break that promise and sending
	// the planned value would revert their change, so the apply stops.
	if config.RouteOverrideEnabled.IsNull() && knownBool(plan.RouteOverrideEnabled) && plan.RouteOverrideEnabled.ValueBool() != before.RouteOverrideEnabled {
		diagnostics.AddError("Confluence space settings changed since the plan", fmt.Sprintf("route_override_enabled of space %q changed outside Terraform after the plan was made. Run terraform plan again.", spaceKey))
	}
	if config.ContentMode.IsNull() && knownString(plan.ContentMode) && (before.ContentMode == nil || plan.ContentMode.ValueString() != *before.ContentMode) {
		diagnostics.AddError("Confluence space settings changed since the plan", fmt.Sprintf("content_mode of space %q changed outside Terraform after the plan was made. Run terraform plan again.", spaceKey))
	}
	if diagnostics.HasError() {
		return spaceSettingsResourceModel{}, diagnostics
	}
	routeOverrideEnabled := before.RouteOverrideEnabled
	if knownBool(config.RouteOverrideEnabled) {
		routeOverrideEnabled = config.RouteOverrideEnabled.ValueBool()
	}
	update := UpdateSpaceSettingsRequest{RouteOverrideEnabled: &routeOverrideEnabled, ContentMode: before.ContentMode}
	if knownString(config.ContentMode) {
		value := config.ContentMode.ValueString()
		update.ContentMode = &value
	}
	if err := r.client.UpdateSpaceSettings(ctx, spaceKey, update); err != nil {
		diagnostics.AddError("Unable to update Confluence space settings", err.Error())
		return spaceSettingsResourceModel{}, diagnostics
	}
	current, err := r.client.GetSpaceSettings(ctx, spaceKey)
	if err != nil {
		diagnostics.AddError("Unable to read Confluence space settings", err.Error())
		return spaceSettingsResourceModel{}, diagnostics
	}
	if !confirmsSpaceSettings(update, current) {
		diagnostics.AddError(
			"Confluence space settings were not applied",
			fmt.Sprintf("Confluence accepted the update, but a read of space %q afterwards returned route_override_enabled=%t and content_mode=%s.", spaceKey, current.RouteOverrideEnabled, displayOptional(current.ContentMode)),
		)
		return spaceSettingsResourceModel{}, diagnostics
	}
	return spaceSettingsState(spaceKey, current), diagnostics
}

func (r *spaceSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state spaceSettingsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, err := r.client.GetSpaceSettings(ctx, state.SpaceKey.ValueString())
	// A 404 may mean a deleted space or one the credential cannot view, and
	// neither getSpaces nor any other read tells them apart by key. Removing
	// the resource is safe either way: the create it plans begins with a read
	// that fails before any write when the space cannot be viewed.
	if confluence.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence space settings", err.Error())
		return
	}
	next := spaceSettingsState(state.SpaceKey.ValueString(), current)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &spaceSettingsIdentity{SpaceKey: next.SpaceKey})...)
}

// Delete leaves the settings in place: Confluence has no operation that
// resets them, and the space they belong to is not owned by this resource.
func (r *spaceSettingsResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

func (r *spaceSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var spaceKey string
	switch {
	case req.ID != "":
		spaceKey = req.ID
	case req.Identity != nil:
		var identity spaceSettingsIdentity
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		spaceKey = identity.SpaceKey.ValueString()
	}
	spaceKey = strings.TrimSpace(spaceKey)
	if spaceKey == "" {
		resp.Diagnostics.AddAttributeError(path.Root("space_key"), "Invalid import identifier", "Expected a non-empty Confluence space key.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("space_key"), spaceKey)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &spaceSettingsIdentity{SpaceKey: types.StringValue(spaceKey)})...)
}

func spaceSettingsState(spaceKey string, settings SpaceSettings) spaceSettingsResourceModel {
	return spaceSettingsResourceModel{
		SpaceKey:             types.StringValue(spaceKey),
		RouteOverrideEnabled: types.BoolValue(settings.RouteOverrideEnabled),
		ContentMode:          types.StringPointerValue(settings.ContentMode),
	}
}

// confirmsSpaceSettings reports whether a read shows every value the update
// sent.
func confirmsSpaceSettings(update UpdateSpaceSettingsRequest, current SpaceSettings) bool {
	if update.RouteOverrideEnabled != nil && *update.RouteOverrideEnabled != current.RouteOverrideEnabled {
		return false
	}
	if update.ContentMode != nil && (current.ContentMode == nil || *current.ContentMode != *update.ContentMode) {
		return false
	}
	return true
}

func displayOptional(value *string) string {
	if value == nil {
		return "null"
	}
	return *value
}

func knownBool(value types.Bool) bool {
	return !value.IsNull() && !value.IsUnknown()
}
