package graphql

import (
	"context"

	"github.com/folio-sec/terraform-provider-atlassian/internal/docs"
	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSourceWithConfigure = &systemOperationRoleConfigurationsDataSource{}

type systemOperationRoleConfigurationsDataSource struct{ client *Service }

type systemOperationRoleConfigurationsModel struct {
	Configurations types.Set `tfsdk:"configurations"`
}

type systemOperationRoleConfigurationRowModel struct {
	SystemOperation types.String `tfsdk:"system_operation"`
	Description     types.String `tfsdk:"description"`
	RoleID          types.String `tfsdk:"role_id"`
	DefaultRoleID   types.String `tfsdk:"default_role_id"`
}

func systemOperationRoleConfigurationRowTypes() map[string]attr.Type {
	return map[string]attr.Type{"system_operation": types.StringType, "description": types.StringType, "role_id": types.StringType, "default_role_id": types.StringType}
}

// NewSystemOperationRoleConfigurationsDataSource returns the data source that
// lists the role of every Confluence system operation.
func NewSystemOperationRoleConfigurationsDataSource() datasource.DataSource {
	return &systemOperationRoleConfigurationsDataSource{}
}

func (d *systemOperationRoleConfigurationsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_system_operation_role_configurations"
}

func (d *systemOperationRoleConfigurationsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: docs.Description("Lists the space role each Confluence system operation grants.", undocumentedAPI, unscopedTokenOnly) + scopesNote,
		Attributes: map[string]schema.Attribute{
			"configurations": schema.SetNestedAttribute{
				Description: "Role configuration of each system operation.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"system_operation": schema.StringAttribute{Description: "System operation, such as `SPACE_OWNER`.", Computed: true},
					"description":      schema.StringAttribute{Description: "Description of the operation.", Computed: true},
					"role_id":          schema.StringAttribute{Description: "ID of the role set as an override, or null when no override is set.", Computed: true},
					"default_role_id":  schema.StringAttribute{Description: "ID of the role the operation grants when no override is set.", Computed: true},
				}},
			},
		},
	}
}

func (d *systemOperationRoleConfigurationsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if service := configuredService(req.ProviderData, &resp.Diagnostics); service != nil {
		d.client = service
	}
}

func (d *systemOperationRoleConfigurationsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	configurations, err := d.client.GetSystemOperationRoleConfigurations(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence system operation roles", err.Error())
		return
	}
	rows := make([]systemOperationRoleConfigurationRowModel, 0, len(configurations))
	for _, c := range configurations {
		rows = append(rows, systemOperationRoleConfigurationRowModel{
			SystemOperation: types.StringValue(c.SystemOperation), Description: types.StringValue(c.Description),
			RoleID: types.StringPointerValue(c.RoleID), DefaultRoleID: types.StringValue(c.DefaultRoleID),
		})
	}
	set, diagnostics := types.SetValueFrom(ctx, types.ObjectType{AttrTypes: systemOperationRoleConfigurationRowTypes()}, rows)
	resp.Diagnostics.Append(diagnostics...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &systemOperationRoleConfigurationsModel{Configurations: set})...)
}
