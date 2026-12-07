package organization

import (
	"context"
	"fmt"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client"
	organizationclient "github.com/folio-sec/terraform-provider-atlassian/internal/client/admin/organization"
	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSourceWithConfigure = &groupRoleAssignmentsDataSource{}

type groupRoleAssignmentsDataSource struct {
	client *organizationclient.Service
}

type groupRoleAssignmentsDataSourceModel struct {
	OrganizationID  types.String `tfsdk:"organization_id"`
	DirectoryID     types.String `tfsdk:"directory_id"`
	GroupID         types.String `tfsdk:"group_id"`
	DirectoryIDs    types.Set    `tfsdk:"directory_ids"`
	ResourceOwners  types.Set    `tfsdk:"resource_owners"`
	ResourceIDs     types.Set    `tfsdk:"resource_ids"`
	RoleIDs         types.Set    `tfsdk:"role_ids"`
	RoleAssignments types.Set    `tfsdk:"role_assignments"`
}

type groupRoleAssignmentModel struct {
	ResourceID    types.String `tfsdk:"resource_id"`
	ResourceOwner types.String `tfsdk:"resource_owner"`
	DefaultRole   types.String `tfsdk:"default_role"`
	Roles         types.Set    `tfsdk:"roles"`
}

var groupRoleAssignmentAttributeTypes = map[string]attr.Type{
	"resource_id":    types.StringType,
	"resource_owner": types.StringType,
	"default_role":   types.StringType,
	"roles":          types.SetType{ElemType: types.StringType},
}

func NewGroupRoleAssignmentsDataSource() datasource.DataSource {
	return &groupRoleAssignmentsDataSource{}
}

func (d *groupRoleAssignmentsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_organization_group_role_assignments"
}

func (d *groupRoleAssignmentsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computedString := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Description: description, Computed: true}
	}
	attributes := roleAssignmentFilterAttributes()
	attributes["organization_id"] = schema.StringAttribute{Description: "Atlassian organization ID used in the Organization API path.", Required: true, Validators: groupStringValidators}
	attributes["directory_id"] = schema.StringAttribute{Description: "Directory containing the group.", Required: true, Validators: groupStringValidators}
	attributes["group_id"] = schema.StringAttribute{Description: "Unique Atlassian group ID.", Required: true, Validators: groupStringValidators}
	attributes["role_assignments"] = schema.SetNestedAttribute{
		Description: "The group's role assignments, one entry per resource. The set is empty when none match.",
		Computed:    true,
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"resource_id":    computedString("Resource ARI the roles apply to."),
			"resource_owner": computedString("Owner of the resource, such as jira or confluence."),
			"default_role":   computedString("Role the resource grants by default. It does not mean the group holds that role; see roles."),
			"roles": schema.SetAttribute{
				Description: "Roles assigned to the group on the resource.",
				Computed:    true, ElementType: types.StringType,
			},
		}},
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads all pages of a group's role assignments in an Atlassian organization.\n\n## Required OAuth scopes\n\n- `read:groups:admin`\n",
		Attributes:          attributes,
	}
}

func (d *groupRoleAssignmentsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	atlassianClient, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *client.Client, got %T", req.ProviderData))
		return
	}
	if atlassianClient.Organization == nil {
		resp.Diagnostics.AddError("Admin API is not configured", "Set admin_api_key or ATLASSIAN_ADMIN_API_KEY to use organization data sources.")
		return
	}
	d.client = atlassianClient.Organization
}

func (d *groupRoleAssignmentsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var config groupRoleAssignmentsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	filter, diags := roleAssignmentFilter(ctx, config.DirectoryIDs, config.ResourceOwners, config.ResourceIDs, config.RoleIDs)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	assignments, err := d.client.GetGroupRoleAssignments(ctx, config.OrganizationID.ValueString(), config.DirectoryID.ValueString(), config.GroupID.ValueString(), filter)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read group role assignments", err.Error())
		return
	}
	results := make([]groupRoleAssignmentModel, 0, len(assignments))
	for _, assignment := range assignments {
		roles := []string{}
		if assignment.Roles != nil {
			roles = *assignment.Roles
		}
		roleSet, diags := types.SetValueFrom(ctx, types.StringType, roles)
		resp.Diagnostics.Append(diags...)
		model := groupRoleAssignmentModel{
			ResourceID:    nullableStringValue(assignment.ResourceId),
			ResourceOwner: nullableStringValue(assignment.ResourceOwner),
			DefaultRole:   types.StringNull(),
			Roles:         roleSet,
		}
		if defaultRole, err := assignment.DefaultRole.Get(); err == nil {
			model.DefaultRole = types.StringValue(defaultRole)
		}
		results = append(results, model)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	set, diags := types.SetValueFrom(ctx, types.ObjectType{AttrTypes: groupRoleAssignmentAttributeTypes}, results)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	config.RoleAssignments = set
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}
