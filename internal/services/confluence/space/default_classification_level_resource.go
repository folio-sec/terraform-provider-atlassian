package space

import (
	"context"
	"fmt"
	"strings"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client"
	"github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence"
	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.Resource = &defaultClassificationLevelResource{}
var _ resource.ResourceWithIdentity = &defaultClassificationLevelResource{}
var _ resource.ResourceWithImportState = &defaultClassificationLevelResource{}

type defaultClassificationLevelResource struct{ client *Service }

type defaultClassificationLevelResourceModel struct {
	SpaceID               types.String `tfsdk:"space_id"`
	ClassificationLevelID types.String `tfsdk:"classification_level_id"`
}

type defaultClassificationLevelIdentity struct {
	SpaceID types.String `tfsdk:"space_id"`
}

// NewDefaultClassificationLevelResource returns the resource that manages the
// default classification level of a Confluence space.
func NewDefaultClassificationLevelResource() resource.Resource {
	return &defaultClassificationLevelResource{}
}

func (r *defaultClassificationLevelResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_space_default_classification_level"
}

func (r *defaultClassificationLevelResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the default classification level of a Confluence space. Destroying the resource removes the default.\n\n" +
			"Data classification requires a Confluence edition that includes it; on other sites every operation returns `404 Feature is disabled`.\n\n" +
			"## Required OAuth scopes\n\n- `read:space:confluence`\n- `write:space:confluence`\n",
		Attributes: map[string]schema.Attribute{
			"space_id": schema.StringAttribute{
				Description:   "Numeric-string ID of the space.",
				Required:      true,
				Validators:    []validator.String{numericIDValidator},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			// The request body names this field id. It is renamed here because
			// a Terraform attribute called id conventionally identifies the
			// resource itself, and this value identifies a classification
			// level rather than the space default that the resource manages.
			"classification_level_id": schema.StringAttribute{
				Description: "ID of the classification level to use as the default of the space. `atlassian_confluence_classification_levels` lists the IDs.",
				Required:    true,
				Validators:  []validator.String{validation.NonBlank},
			},
		},
	}
}

func (r *defaultClassificationLevelResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"space_id": identityschema.StringAttribute{Description: "Numeric-string ID of the space.", RequiredForImport: true},
	}}
}

func (r *defaultClassificationLevelResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *defaultClassificationLevelResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan defaultClassificationLevelResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	next, diagnostics := r.put(ctx, plan)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &defaultClassificationLevelIdentity{SpaceID: next.SpaceID})...)
}

func (r *defaultClassificationLevelResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan defaultClassificationLevelResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	next, diagnostics := r.put(ctx, plan)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &defaultClassificationLevelIdentity{SpaceID: next.SpaceID})...)
}

// put sets the default and confirms it with a read. Create and Update share
// it because the API has one write operation for both.
func (r *defaultClassificationLevelResource) put(ctx context.Context, plan defaultClassificationLevelResourceModel) (defaultClassificationLevelResourceModel, diag.Diagnostics) {
	var diagnostics diag.Diagnostics
	if r.client == nil {
		providerdata.AddNotConfiguredError(&diagnostics)
		return plan, diagnostics
	}
	spaceID, levelID := plan.SpaceID.ValueString(), plan.ClassificationLevelID.ValueString()
	if err := r.client.PutSpaceDefaultClassificationLevel(ctx, spaceID, levelID); err != nil {
		diagnostics.AddError("Unable to set Confluence space default classification level", err.Error())
		return plan, diagnostics
	}
	current, err := r.client.GetSpaceDefaultClassificationLevel(ctx, spaceID)
	if err != nil {
		diagnostics.AddError("Unable to confirm Confluence space default classification level", err.Error())
		return plan, diagnostics
	}
	if current.ID != levelID {
		diagnostics.AddError(
			"Confluence space default classification level was not applied",
			fmt.Sprintf("Confluence accepted the update, but a read of space %q afterwards returned classification level %q instead of %q.", spaceID, current.ID, levelID),
		)
		return plan, diagnostics
	}
	return defaultClassificationLevelResourceModel{SpaceID: plan.SpaceID, ClassificationLevelID: types.StringValue(current.ID)}, diagnostics
}

func (r *defaultClassificationLevelResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state defaultClassificationLevelResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current, err := r.client.GetSpaceDefaultClassificationLevel(ctx, state.SpaceID.ValueString())
	// The API documents 404 for a space without a default, for a site
	// without data classification, and for a space the caller cannot view.
	// In each case Terraform cannot keep tracking a default it cannot read.
	// Dropping it from state deletes nothing: the create the next plan
	// proposes either sets the default again or reports why it cannot.
	if confluence.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence space default classification level", err.Error())
		return
	}
	next := defaultClassificationLevelResourceModel{SpaceID: state.SpaceID, ClassificationLevelID: types.StringValue(current.ID)}
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &defaultClassificationLevelIdentity{SpaceID: next.SpaceID})...)
}

func (r *defaultClassificationLevelResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state defaultClassificationLevelResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	spaceID := state.SpaceID.ValueString()
	err := r.client.DeleteSpaceDefaultClassificationLevel(ctx, spaceID)
	if err == nil {
		return
	}
	// A 404 is settled by the same read Read performs: the default is gone
	// only if the space no longer reports one.
	if confluence.IsNotFound(err) {
		if _, readErr := r.client.GetSpaceDefaultClassificationLevel(ctx, spaceID); confluence.IsNotFound(readErr) {
			return
		}
	}
	resp.Diagnostics.AddError("Unable to delete Confluence space default classification level", err.Error())
}

func (r *defaultClassificationLevelResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var spaceID string
	switch {
	case req.ID != "":
		spaceID = req.ID
	case req.Identity != nil:
		var identity defaultClassificationLevelIdentity
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		spaceID = identity.SpaceID.ValueString()
	}
	spaceID = strings.TrimSpace(spaceID)
	if !numericIDPattern.MatchString(spaceID) {
		resp.Diagnostics.AddAttributeError(path.Root("space_id"), "Invalid import identifier", "Expected a numeric-string space ID.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("space_id"), spaceID)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &defaultClassificationLevelIdentity{SpaceID: types.StringValue(spaceID)})...)
}
