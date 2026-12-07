package space

import (
	"context"

	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ datasource.DataSource = &defaultClassificationLevelDataSource{}
	_ datasource.DataSource = &classificationLevelsDataSource{}
)

var classificationLevelAttributeTypes = map[string]attr.Type{
	"id":          types.StringType,
	"name":        types.StringType,
	"description": types.StringType,
	"guideline":   types.StringType,
	"status":      types.StringType,
	"color":       types.StringType,
	"order":       types.Float64Type,
}

func classificationLevelAttributes() map[string]schema.Attribute {
	computed := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Description: description, Computed: true}
	}
	return map[string]schema.Attribute{
		"id":          computed("ID of the classification level."),
		"name":        computed("Name of the classification level."),
		"description": computed("Description of the classification level."),
		"guideline":   computed("Guideline of the classification level."),
		"status":      computed("Status of the classification level: `PUBLISHED`, `ARCHIVED`, or `DRAFT`."),
		"color":       computed("Color of the classification level."),
		"order":       schema.Float64Attribute{Description: "Order of the classification level.", Computed: true},
	}
}

func classificationLevelValues(level ClassificationLevel) map[string]attr.Value {
	return map[string]attr.Value{
		"id":          types.StringValue(level.ID),
		"name":        types.StringValue(level.Name),
		"description": types.StringValue(level.Description),
		"guideline":   types.StringValue(level.Guideline),
		"status":      types.StringValue(level.Status),
		"color":       types.StringValue(level.Color),
		"order":       types.Float64PointerValue(level.Order),
	}
}

type defaultClassificationLevelDataSource struct{ client *Service }

type defaultClassificationLevelDataSourceModel struct {
	SpaceID     types.String  `tfsdk:"space_id"`
	ID          types.String  `tfsdk:"id"`
	Name        types.String  `tfsdk:"name"`
	Description types.String  `tfsdk:"description"`
	Guideline   types.String  `tfsdk:"guideline"`
	Status      types.String  `tfsdk:"status"`
	Color       types.String  `tfsdk:"color"`
	Order       types.Float64 `tfsdk:"order"`
}

// NewDefaultClassificationLevelDataSource returns the default classification
// level of a Confluence space.
func NewDefaultClassificationLevelDataSource() datasource.DataSource {
	return &defaultClassificationLevelDataSource{}
}

func (d *defaultClassificationLevelDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_space_default_classification_level"
}

func (d *defaultClassificationLevelDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attributes := classificationLevelAttributes()
	attributes["space_id"] = schema.StringAttribute{Description: "Numeric-string ID of the space.", Required: true, Validators: []validator.String{numericIDValidator}}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads the default classification level of a Confluence space. Confluence returns 404 when the space has no default or the site does not include data classification, and the read fails in both cases.\n\n## Required OAuth scopes\n\n- `read:space:confluence`\n",
		Attributes:          attributes,
	}
}

func (d *defaultClassificationLevelDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureSpaceDataSource(req, resp)
}

func (d *defaultClassificationLevelDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var config defaultClassificationLevelDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	level, err := d.client.GetSpaceDefaultClassificationLevel(ctx, config.SpaceID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence space default classification level", err.Error())
		return
	}
	state := defaultClassificationLevelDataSourceModel{
		SpaceID: config.SpaceID, ID: types.StringValue(level.ID), Name: types.StringValue(level.Name),
		Description: types.StringValue(level.Description), Guideline: types.StringValue(level.Guideline),
		Status: types.StringValue(level.Status), Color: types.StringValue(level.Color), Order: types.Float64PointerValue(level.Order),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

type classificationLevelsDataSource struct{ client *Service }

type classificationLevelsDataSourceModel struct {
	ClassificationLevels types.Set `tfsdk:"classification_levels"`
}

// NewClassificationLevelsDataSource returns the classification levels
// available on the Confluence site.
func NewClassificationLevelsDataSource() datasource.DataSource {
	return &classificationLevelsDataSource{}
}

func (d *classificationLevelsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_classification_levels"
}

func (d *classificationLevelsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads the classification levels available on the Confluence site. Confluence answers 404 when the site has no classification levels, when its edition does not include data classification, and when the caller cannot access the site, so the read fails in each of those cases rather than returning an empty set.\n\n## Required OAuth scopes\n\n- `read:configuration:confluence`\n",
		Attributes: map[string]schema.Attribute{
			"classification_levels": schema.SetNestedAttribute{
				Description:  "Classification levels available on the site.",
				Computed:     true,
				NestedObject: schema.NestedAttributeObject{Attributes: classificationLevelAttributes()},
			},
		},
	}
}

func (d *classificationLevelsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configureSpaceDataSource(req, resp)
}

func (d *classificationLevelsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	levels, err := d.client.GetClassificationLevels(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence classification levels", err.Error())
		return
	}
	elements := make([]attr.Value, 0, len(levels))
	for _, level := range levels {
		element, diagnostics := types.ObjectValue(classificationLevelAttributeTypes, classificationLevelValues(level))
		resp.Diagnostics.Append(diagnostics...)
		if resp.Diagnostics.HasError() {
			return
		}
		elements = append(elements, element)
	}
	set, diagnostics := types.SetValue(types.ObjectType{AttrTypes: classificationLevelAttributeTypes}, elements)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &classificationLevelsDataSourceModel{ClassificationLevels: set})...)
}
