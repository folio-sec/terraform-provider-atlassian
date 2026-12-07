package space

import (
	"context"

	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &spaceSettingsDataSource{}

type spaceSettingsDataSource struct{ client *Service }

type spaceSettingsDataSourceModel struct {
	SpaceKey             types.String `tfsdk:"space_key"`
	RouteOverrideEnabled types.Bool   `tfsdk:"route_override_enabled"`
	ContentMode          types.String `tfsdk:"content_mode"`
	Editor               types.Object `tfsdk:"editor"`
}

var spaceEditorAttributeTypes = map[string]attr.Type{
	"page":     types.StringType,
	"blogpost": types.StringType,
	"default":  types.StringType,
}

// NewSettingsDataSource returns the Confluence space settings data source.
func NewSettingsDataSource() datasource.DataSource { return &spaceSettingsDataSource{} }

func (d *spaceSettingsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_space_settings"
}

func (d *spaceSettingsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads the settings of a Confluence space through the v1 space settings API.\n\n## Required OAuth scopes\n\n- `read:confluence-space.summary`\n",
		Attributes: map[string]schema.Attribute{
			"space_key": schema.StringAttribute{
				Description: "Key of the space.",
				Required:    true,
				Validators:  []validator.String{validation.NonBlank},
			},
			"route_override_enabled": schema.BoolAttribute{
				Description: "Whether an app-provided space theme may display a page other than the space homepage at the root URL of the space.",
				Computed:    true,
			},
			"content_mode": schema.StringAttribute{
				Description: "Content rendering mode of the space: `standard` or `compact`. Null when Confluence does not return a value.",
				Computed:    true,
			},
			"editor": schema.SingleNestedAttribute{
				Description: "Editor versions used in the space. Null when Confluence does not return them.",
				Computed:    true,
				Attributes: map[string]schema.Attribute{
					"page":     schema.StringAttribute{Description: "Editor version for pages.", Computed: true},
					"blogpost": schema.StringAttribute{Description: "Editor version for blog posts.", Computed: true},
					"default":  schema.StringAttribute{Description: "Default editor version.", Computed: true},
				},
			},
		},
	}
}

func (d *spaceSettingsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureSpaceDataSource(req, resp)
}

func (d *spaceSettingsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var config spaceSettingsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	settings, err := d.client.GetSpaceSettings(ctx, config.SpaceKey.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence space settings", err.Error())
		return
	}
	editor := types.ObjectNull(spaceEditorAttributeTypes)
	if settings.Editor != nil {
		value, diagnostics := types.ObjectValue(spaceEditorAttributeTypes, map[string]attr.Value{
			"page":     types.StringValue(settings.Editor.Page),
			"blogpost": types.StringValue(settings.Editor.Blogpost),
			"default":  types.StringValue(settings.Editor.Default),
		})
		resp.Diagnostics.Append(diagnostics...)
		if resp.Diagnostics.HasError() {
			return
		}
		editor = value
	}
	state := spaceSettingsDataSourceModel{
		SpaceKey:             config.SpaceKey,
		RouteOverrideEnabled: types.BoolValue(settings.RouteOverrideEnabled),
		ContentMode:          types.StringPointerValue(settings.ContentMode),
		Editor:               editor,
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
