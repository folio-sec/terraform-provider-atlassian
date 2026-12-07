package space

import (
	"context"
	"fmt"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client"
	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework-jsontypes/jsontypes"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ datasource.DataSource = &spacePropertyDataSource{}
	_ datasource.DataSource = &spacePropertiesDataSource{}
)

var spacePropertyAttributeTypes = map[string]attr.Type{
	"id":             types.StringType,
	"key":            types.StringType,
	"value":          jsontypes.NormalizedType{},
	"version_number": types.Int64Type,
}

func spacePropertyComputedAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"key":            schema.StringAttribute{Description: "Key of the space property.", Computed: true},
		"value":          schema.StringAttribute{CustomType: jsontypes.NormalizedType{}, Description: "Value of the space property, as a JSON document.", Computed: true},
		"version_number": schema.Int64Attribute{Description: "Current version number of the space property.", Computed: true},
	}
}

func configureSpaceDataSource(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) *Service {
	if req.ProviderData == nil {
		return nil
	}
	atlassianClient, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *client.Client, got %T", req.ProviderData))
		return nil
	}
	if atlassianClient.Confluence == nil {
		resp.Diagnostics.AddError("Confluence is not configured", "Set site_url plus basic_auth or service_account to use Confluence data sources.")
		return nil
	}
	return NewService(atlassianClient.Confluence)
}

type spacePropertyDataSource struct{ client *Service }

type spacePropertyDataSourceModel struct {
	SpaceID       types.String         `tfsdk:"space_id"`
	ID            types.String         `tfsdk:"id"`
	Key           types.String         `tfsdk:"key"`
	Value         jsontypes.Normalized `tfsdk:"value"`
	VersionNumber types.Int64          `tfsdk:"version_number"`
}

// NewPropertyDataSource returns one Confluence space property by ID.
func NewPropertyDataSource() datasource.DataSource { return &spacePropertyDataSource{} }

func (d *spacePropertyDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_space_property"
}

func (d *spacePropertyDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attributes := spacePropertyComputedAttributes()
	attributes["space_id"] = schema.StringAttribute{Description: "Numeric-string ID of the space.", Required: true, Validators: []validator.String{numericIDValidator}}
	attributes["id"] = schema.StringAttribute{Description: "Numeric-string ID of the space property.", Required: true, Validators: []validator.String{numericIDValidator}}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads one Confluence space property by ID.\n\n## Required OAuth scopes\n\n- `read:space:confluence`\n",
		Attributes:          attributes,
	}
}

func (d *spacePropertyDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureSpaceDataSource(req, resp)
}

func (d *spacePropertyDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var config spacePropertyDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	property, err := d.client.GetSpacePropertyByID(ctx, config.SpaceID.ValueString(), config.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence space property", err.Error())
		return
	}
	state := spacePropertyDataSourceModel{
		SpaceID:       config.SpaceID,
		ID:            types.StringValue(property.ID),
		Key:           types.StringValue(property.Key),
		Value:         jsontypes.NewNormalizedValue(property.Value),
		VersionNumber: types.Int64Value(property.VersionNumber),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

type spacePropertiesDataSource struct{ client *Service }

type spacePropertiesDataSourceModel struct {
	SpaceID    types.String `tfsdk:"space_id"`
	Key        types.String `tfsdk:"key"`
	Properties types.Set    `tfsdk:"properties"`
}

// NewPropertiesDataSource returns the properties of a Confluence space.
func NewPropertiesDataSource() datasource.DataSource { return &spacePropertiesDataSource{} }

func (d *spacePropertiesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_space_properties"
}

func (d *spacePropertiesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attributes := spacePropertyComputedAttributes()
	attributes["id"] = schema.StringAttribute{Description: "ID of the space property.", Computed: true}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads the properties of a Confluence space, following every page.\n\n## Required OAuth scopes\n\n- `read:space:confluence`\n",
		Attributes: map[string]schema.Attribute{
			"space_id": schema.StringAttribute{Description: "Numeric-string ID of the space.", Required: true, Validators: []validator.String{numericIDValidator}},
			"key": schema.StringAttribute{
				Description: "Return only the property with this key.",
				Optional:    true,
				Validators:  []validator.String{validation.NonBlank},
			},
			"properties": schema.SetNestedAttribute{
				Description:  "Space properties that match.",
				Computed:     true,
				NestedObject: schema.NestedAttributeObject{Attributes: attributes},
			},
		},
	}
}

func (d *spacePropertiesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureSpaceDataSource(req, resp)
}

func (d *spacePropertiesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var config spacePropertiesDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	properties, err := d.client.GetSpaceProperties(ctx, config.SpaceID.ValueString(), config.Key.ValueStringPointer())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence space properties", err.Error())
		return
	}
	elementType := types.ObjectType{AttrTypes: spacePropertyAttributeTypes}
	elements := make([]attr.Value, 0, len(properties))
	for _, property := range properties {
		element, diagnostics := types.ObjectValue(spacePropertyAttributeTypes, map[string]attr.Value{
			"id":             types.StringValue(property.ID),
			"key":            types.StringValue(property.Key),
			"value":          jsontypes.NewNormalizedValue(property.Value),
			"version_number": types.Int64Value(property.VersionNumber),
		})
		resp.Diagnostics.Append(diagnostics...)
		if resp.Diagnostics.HasError() {
			return
		}
		elements = append(elements, element)
	}
	set, diagnostics := types.SetValue(elementType, elements)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	config.Properties = set
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}
