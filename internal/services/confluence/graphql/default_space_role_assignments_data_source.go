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

var _ datasource.DataSourceWithConfigure = &defaultSpaceRoleAssignmentsDataSource{}

type defaultSpaceRoleAssignmentsDataSource struct{ client *Service }

type defaultSpaceRoleAssignmentsModel struct {
	Assignments types.Set `tfsdk:"assignments"`
}

type defaultSpaceRoleAssignmentRowModel struct {
	PrincipalType types.String `tfsdk:"principal_type"`
	PrincipalID   types.String `tfsdk:"principal_id"`
	DisplayName   types.String `tfsdk:"display_name"`
	RoleID        types.String `tfsdk:"role_id"`
}

func defaultSpaceRoleAssignmentRowTypes() map[string]attr.Type {
	return map[string]attr.Type{"principal_type": types.StringType, "principal_id": types.StringType, "display_name": types.StringType, "role_id": types.StringType}
}

// NewDefaultSpaceRoleAssignmentsDataSource returns the data source that lists
// the default space role assignments.
func NewDefaultSpaceRoleAssignmentsDataSource() datasource.DataSource {
	return &defaultSpaceRoleAssignmentsDataSource{}
}

func (d *defaultSpaceRoleAssignmentsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_default_space_role_assignments"
}

func (d *defaultSpaceRoleAssignmentsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: docs.Description("Lists the roles principals receive by default in newly created Confluence spaces.", undocumentedAPI, unscopedTokenOnly) + scopesNote,
		Attributes: map[string]schema.Attribute{
			"assignments": schema.SetNestedAttribute{
				Description: "Default space role assignments.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"principal_type": schema.StringAttribute{Description: "Principal type: `ACCESS_CLASS`, `AGENT`, `APP`, `GROUP`, or `USER`, or `GUEST` for a guest, which the resource cannot manage.", Computed: true},
					"principal_id":   schema.StringAttribute{Description: "ID of the principal.", Computed: true},
					"display_name":   schema.StringAttribute{Description: "Display name of the principal.", Computed: true},
					"role_id":        schema.StringAttribute{Description: "ID of the space role.", Computed: true},
				}},
			},
		},
	}
}

func (d *defaultSpaceRoleAssignmentsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if service := configuredService(req.ProviderData, &resp.Diagnostics); service != nil {
		d.client = service
	}
}

func (d *defaultSpaceRoleAssignmentsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	assignments, err := d.client.GetDefaultSpaceRoleAssignments(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence default space roles", err.Error())
		return
	}
	rows := make([]defaultSpaceRoleAssignmentRowModel, 0, len(assignments))
	for _, a := range assignments {
		rows = append(rows, defaultSpaceRoleAssignmentRowModel{
			PrincipalType: types.StringValue(a.Principal.Type), PrincipalID: types.StringValue(a.Principal.ID),
			DisplayName: types.StringValue(a.DisplayName), RoleID: types.StringValue(a.RoleID),
		})
	}
	set, diagnostics := types.SetValueFrom(ctx, types.ObjectType{AttrTypes: defaultSpaceRoleAssignmentRowTypes()}, rows)
	resp.Diagnostics.Append(diagnostics...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &defaultSpaceRoleAssignmentsModel{Assignments: set})...)
}
