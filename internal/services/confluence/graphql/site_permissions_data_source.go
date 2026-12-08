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

var _ datasource.DataSourceWithConfigure = &sitePermissionsDataSource{}

type sitePermissionsDataSource struct{ client *Service }

// sitePermissionsModel mirrors SitePermission. Only its groups are exposed so
// far; the users, anonymous access and unlicensed access it also carries can
// be added as sibling attributes without reshaping this one.
type sitePermissionsModel struct {
	Groups types.Set `tfsdk:"groups"`
}

type sitePermissionGroupRowModel struct {
	ID         types.String `tfsdk:"id"`
	Name       types.String `tfsdk:"name"`
	Operations types.Set    `tfsdk:"operations"`
}

func sitePermissionGroupRowTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"id": types.StringType, "name": types.StringType,
		"operations": types.SetType{ElemType: types.ObjectType{AttrTypes: siteOperationAttributeTypes()}},
	}
}

// NewSitePermissionsDataSource returns the data source that lists the
// Confluence site permissions.
func NewSitePermissionsDataSource() datasource.DataSource { return &sitePermissionsDataSource{} }

func (d *sitePermissionsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_site_permissions"
}

func (d *sitePermissionsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: docs.Description("Lists the Confluence site permissions (global permissions) held by groups.", undocumentedAPI, unscopedTokenOnly) + scopesNote,
		Attributes: map[string]schema.Attribute{
			"groups": schema.SetNestedAttribute{
				Description: "Groups that hold at least one site permission.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":   schema.StringAttribute{Description: "ID of the group.", Computed: true},
					"name": schema.StringAttribute{Description: "Name of the group.", Computed: true},
					"operations": schema.SetNestedAttribute{
						Description: "Operations the group holds.",
						Computed:    true,
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"operation":   schema.StringAttribute{Description: "Operation, such as `create`.", Computed: true},
							"target_type": schema.StringAttribute{Description: "Target type the operation applies to, such as `space`.", Computed: true},
						}},
					},
				}},
			},
		},
	}
}

func (d *sitePermissionsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if service := configuredService(req.ProviderData, &resp.Diagnostics); service != nil {
		d.client = service
	}
}

func (d *sitePermissionsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	groups, err := d.client.GetSitePermissionGroups(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence site permissions", err.Error())
		return
	}
	rows := make([]sitePermissionGroupRowModel, 0, len(groups))
	for _, g := range groups {
		operations, diagnostics := operationsSet(ctx, g.Operations)
		resp.Diagnostics.Append(diagnostics...)
		rows = append(rows, sitePermissionGroupRowModel{ID: types.StringValue(g.ID), Name: types.StringValue(g.Name), Operations: operations})
	}
	set, diagnostics := types.SetValueFrom(ctx, types.ObjectType{AttrTypes: sitePermissionGroupRowTypes()}, rows)
	resp.Diagnostics.Append(diagnostics...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &sitePermissionsModel{Groups: set})...)
}
