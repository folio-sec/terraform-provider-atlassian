package space

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client"
	"github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence"
	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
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

var _ resource.Resource = &spacePropertyResource{}
var _ resource.ResourceWithIdentity = &spacePropertyResource{}
var _ resource.ResourceWithImportState = &spacePropertyResource{}

type spacePropertyResource struct{ client *Service }

type spacePropertyResourceModel struct {
	SpaceID       types.String         `tfsdk:"space_id"`
	ID            types.String         `tfsdk:"id"`
	Key           types.String         `tfsdk:"key"`
	Value         jsontypes.Normalized `tfsdk:"value"`
	VersionNumber types.Int64          `tfsdk:"version_number"`
}

type spacePropertyIdentity struct {
	SpaceID types.String `tfsdk:"space_id"`
	ID      types.String `tfsdk:"id"`
}

// NewPropertyResource returns the Confluence space property resource.
func NewPropertyResource() resource.Resource { return &spacePropertyResource{} }

func (r *spacePropertyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_space_property"
}

func (r *spacePropertyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages one Confluence space property, a key-value entry stored on a space.\n\n" +
			"Import with `space_id,id`.\n\n## Required OAuth scopes\n\n- `read:space:confluence`\n- `write:space:confluence`\n",
		Attributes: map[string]schema.Attribute{
			"space_id": schema.StringAttribute{
				Description:   "Numeric-string ID of the space the property belongs to.",
				Required:      true,
				Validators:    []validator.String{numericIDValidator},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"id": schema.StringAttribute{
				Description:   "ID of the space property.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			// updateSpacePropertyById accepts key, so a key change is an
			// in-place update. Only value changes were verified live; a key
			// change is unverified, but the read that confirms every update
			// reports an ignored key change as an error rather than success.
			"key": schema.StringAttribute{
				Description: "Key of the space property.",
				Required:    true,
				Validators:  []validator.String{validation.NonBlank},
			},
			"value": schema.StringAttribute{
				CustomType:  jsontypes.NormalizedType{},
				Description: "Value of the space property, as a JSON document. Use `jsonencode` to build it.",
				Required:    true,
			},
			"version_number": schema.Int64Attribute{
				Description: "Current version number of the space property. Confluence increments it on every update.",
				Computed:    true,
			},
		},
	}
}

func (r *spacePropertyResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"space_id": identityschema.StringAttribute{Description: "Numeric-string ID of the space.", RequiredForImport: true},
		"id":       identityschema.StringAttribute{Description: "ID of the space property.", RequiredForImport: true},
	}}
}

func (r *spacePropertyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *spacePropertyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan spacePropertyResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	spaceID := plan.SpaceID.ValueString()
	created, err := r.client.CreateSpaceProperty(ctx, spaceID, plan.Key.ValueString(), plan.Value.ValueString())
	if err != nil {
		summary, detail := "Unable to create Confluence space property", err.Error()
		switch {
		case created.ID != "":
			// Record the id the server returned so the property is not
			// orphaned; the next refresh reads the rest.
			partial := plan
			partial.ID = types.StringValue(created.ID)
			partial.VersionNumber = types.Int64Null()
			resp.Diagnostics.Append(resp.State.Set(ctx, &partial)...)
			resp.Diagnostics.Append(resp.Identity.Set(ctx, &spacePropertyIdentity{SpaceID: plan.SpaceID, ID: partial.ID})...)
			summary = "Unable to read created Confluence space property"
			detail += ". Terraform recorded the property ID returned by Confluence in state so the property is not orphaned."
		case errors.Is(err, ErrCreatedUnreadable):
			summary = "Unable to read created Confluence space property"
			detail += ". Confluence created the property but its ID could not be read. Look it up with the atlassian_confluence_space_properties data source and its key, then import it with space_id,id."
		case mutationOutcomeMayBeAmbiguous(err):
			summary = "Unable to confirm Confluence space property creation"
			detail += ". The property may or may not have been created. Look it up with the atlassian_confluence_space_properties data source and its key; if it exists, import it with space_id,id."
		}
		resp.Diagnostics.AddError(summary, detail)
		return
	}
	state := spacePropertyState(spaceID, created)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &spacePropertyIdentity{SpaceID: state.SpaceID, ID: state.ID})...)
}

func (r *spacePropertyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state spacePropertyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	spaceID, propertyID := state.SpaceID.ValueString(), state.ID.ValueString()
	current, err := r.client.GetSpacePropertyByID(ctx, spaceID, propertyID)
	if confluence.IsNotFound(err) {
		found, verifyErr := r.spacePropertyAfterNotFound(ctx, spaceID, propertyID)
		if verifyErr != nil {
			resp.Diagnostics.AddError("Unable to verify Confluence space property absence", verifyErr.Error())
			return
		}
		if found == nil {
			resp.State.RemoveResource(ctx)
			return
		}
		current, err = *found, nil
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence space property", err.Error())
		return
	}
	next := spacePropertyState(spaceID, current)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &spacePropertyIdentity{SpaceID: next.SpaceID, ID: next.ID})...)
}

// spacePropertyAfterNotFound decides what a 404 for a property means. The
// API documents the same status for a space the caller cannot view, so the
// property counts as gone only when its space is readable and a property
// read taken after that space read still returns 404: the space read says
// nothing about the permissions behind the earlier property read. It
// returns nil when the property is gone, or the property when the second
// read finds it.
func (r *spacePropertyResource) spacePropertyAfterNotFound(ctx context.Context, spaceID, propertyID string) (*SpaceProperty, error) {
	if _, err := r.client.GetSpaceByID(ctx, spaceID); err != nil {
		return nil, fmt.Errorf("the property read returned 404, and its space could not be read to tell a deleted property from a space the credential cannot view. If the space itself was deleted, remove this resource with terraform state rm: %w", err)
	}
	property, err := r.client.GetSpacePropertyByID(ctx, spaceID, propertyID)
	switch {
	case err == nil:
		return &property, nil
	case confluence.IsNotFound(err):
		return nil, nil
	default:
		return nil, fmt.Errorf("the property read returned 404 and its space is readable, but a second property read failed: %w", err)
	}
}

func (r *spacePropertyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan, state spacePropertyResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	spaceID, propertyID := state.SpaceID.ValueString(), state.ID.ValueString()
	// The next version number comes from a fresh read rather than state, so
	// an update made outside Terraform since the last refresh does not turn
	// into a version conflict.
	current, err := r.client.GetSpacePropertyByID(ctx, spaceID, propertyID)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence space property", err.Error())
		return
	}
	key, value := plan.Key.ValueString(), plan.Value.ValueString()
	mutationErr := r.client.UpdateSpacePropertyByID(ctx, spaceID, propertyID, key, value, current.VersionNumber+1)
	if mutationErr != nil && !mutationOutcomeMayBeAmbiguous(mutationErr) {
		resp.Diagnostics.AddError("Unable to update Confluence space property", mutationErr.Error())
		return
	}
	updated, err := r.client.GetSpacePropertyByID(ctx, spaceID, propertyID)
	if err != nil {
		resp.Diagnostics.AddError("Unable to confirm Confluence space property update", err.Error())
		return
	}
	matches, diagnostics := spacePropertyMatches(ctx, updated, key, plan.Value)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !matches {
		detail := "A read after the update did not return the configured key and value."
		if mutationErr != nil {
			detail = fmt.Sprintf("The update response was ambiguous (%s), and a read afterwards did not return the configured key and value.", mutationErr)
		}
		resp.Diagnostics.AddError("Unable to confirm Confluence space property update", detail)
		return
	}
	next := spacePropertyState(spaceID, updated)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &spacePropertyIdentity{SpaceID: next.SpaceID, ID: next.ID})...)
}

func (r *spacePropertyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var state spacePropertyResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	spaceID, propertyID := state.SpaceID.ValueString(), state.ID.ValueString()
	err := r.client.DeleteSpacePropertyByID(ctx, spaceID, propertyID)
	if err == nil {
		return
	}
	if !confluence.IsNotFound(err) && !mutationOutcomeMayBeAmbiguous(err) {
		resp.Diagnostics.AddError("Unable to delete Confluence space property", err.Error())
		return
	}
	// A 404 or an ambiguous outcome is settled by reading the property: only
	// a 404 from a readable space shows that it is gone.
	_, readErr := r.client.GetSpacePropertyByID(ctx, spaceID, propertyID)
	if readErr == nil {
		resp.Diagnostics.AddError("Unable to delete Confluence space property", fmt.Sprintf("%s. The property is still readable.", err))
		return
	}
	if !confluence.IsNotFound(readErr) {
		resp.Diagnostics.AddError("Unable to confirm Confluence space property deletion", fmt.Sprintf("%s; verification read failed: %s", err, readErr))
		return
	}
	found, verifyErr := r.spacePropertyAfterNotFound(ctx, spaceID, propertyID)
	switch {
	case verifyErr != nil:
		resp.Diagnostics.AddError("Unable to confirm Confluence space property deletion", verifyErr.Error())
	case found != nil:
		resp.Diagnostics.AddError("Unable to delete Confluence space property", fmt.Sprintf("%s. The property is still readable.", err))
	}
}

func (r *spacePropertyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var identity spacePropertyIdentity
	switch {
	case req.ID != "":
		parts := strings.Split(req.ID, ",")
		if len(parts) != 2 {
			resp.Diagnostics.AddError("Invalid import identifier", "Expected space_id,id.")
			return
		}
		identity = spacePropertyIdentity{SpaceID: types.StringValue(strings.TrimSpace(parts[0])), ID: types.StringValue(strings.TrimSpace(parts[1]))}
	case req.Identity != nil:
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}
		identity = spacePropertyIdentity{SpaceID: types.StringValue(strings.TrimSpace(identity.SpaceID.ValueString())), ID: types.StringValue(strings.TrimSpace(identity.ID.ValueString()))}
	default:
		resp.Diagnostics.AddError("Invalid import identifier", "Expected either a string ID or a resource identity.")
		return
	}
	if !numericIDPattern.MatchString(identity.SpaceID.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("space_id"), "Invalid import identifier", "Expected a numeric-string space ID.")
	}
	if !numericIDPattern.MatchString(identity.ID.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("id"), "Invalid import identifier", "Expected a numeric-string space property ID.")
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("space_id"), identity.SpaceID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), identity.ID)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, &identity)...)
}

func spacePropertyState(spaceID string, property SpaceProperty) spacePropertyResourceModel {
	return spacePropertyResourceModel{
		SpaceID:       types.StringValue(spaceID),
		ID:            types.StringValue(property.ID),
		Key:           types.StringValue(property.Key),
		Value:         jsontypes.NewNormalizedValue(property.Value),
		VersionNumber: types.Int64Value(property.VersionNumber),
	}
}

// spacePropertyMatches compares a read with the configuration semantically,
// so key order and whitespace in the JSON value do not count as a mismatch.
func spacePropertyMatches(ctx context.Context, property SpaceProperty, key string, value jsontypes.Normalized) (bool, diag.Diagnostics) {
	if property.Key != key {
		return false, nil
	}
	return value.StringSemanticEquals(ctx, jsontypes.NewNormalizedValue(property.Value))
}
