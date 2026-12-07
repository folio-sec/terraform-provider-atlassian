package organization

import (
	"context"
	"fmt"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client"
	organizationclient "github.com/folio-sec/terraform-provider-atlassian/internal/client/admin/organization"
	"github.com/folio-sec/terraform-provider-atlassian/internal/client/admin/organization/generated"
	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSourceWithConfigure = &userRoleAssignmentsDataSource{}

type userRoleAssignmentsDataSource struct {
	client *organizationclient.Service
}

type userRoleAssignmentsDataSourceModel struct {
	OrganizationID  types.String `tfsdk:"organization_id"`
	DirectoryID     types.String `tfsdk:"directory_id"`
	AccountID       types.String `tfsdk:"account_id"`
	DirectoryIDs    types.Set    `tfsdk:"directory_ids"`
	ResourceOwners  types.Set    `tfsdk:"resource_owners"`
	ResourceIDs     types.Set    `tfsdk:"resource_ids"`
	RoleIDs         types.Set    `tfsdk:"role_ids"`
	RoleAssignments types.Set    `tfsdk:"role_assignments"`
}

type userRoleAssignmentModel struct {
	ResourceID          types.String `tfsdk:"resource_id"`
	ResourceOwner       types.String `tfsdk:"resource_owner"`
	DirectoryID         types.String `tfsdk:"directory_id"`
	UserDirectoryStatus types.String `tfsdk:"user_directory_status"`
	RoleAssignments     types.Set    `tfsdk:"role_assignments"`
}

type roleAssignmentModel struct {
	Role                  types.String `tfsdk:"role"`
	RoleAssignmentMethods types.Set    `tfsdk:"role_assignment_methods"`
}

var roleAssignmentAttributeTypes = map[string]attr.Type{
	"role":                    types.StringType,
	"role_assignment_methods": types.SetType{ElemType: types.StringType},
}

var userRoleAssignmentAttributeTypes = map[string]attr.Type{
	"resource_id":           types.StringType,
	"resource_owner":        types.StringType,
	"directory_id":          types.StringType,
	"user_directory_status": types.StringType,
	"role_assignments":      types.SetType{ElemType: types.ObjectType{AttrTypes: roleAssignmentAttributeTypes}},
}

func NewUserRoleAssignmentsDataSource() datasource.DataSource {
	return &userRoleAssignmentsDataSource{}
}

func (d *userRoleAssignmentsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_organization_user_role_assignments"
}

// roleAssignmentFilterAttributes are the query filters getUserRoleAssignments
// and getGroupRoleAssignments share, with the counts the API accepts.
func roleAssignmentFilterAttributes() map[string]schema.Attribute {
	filterSet := func(description string, maximum int, element validator.String) schema.SetAttribute {
		return schema.SetAttribute{
			Description: description, Optional: true, ElementType: types.StringType,
			Validators: []validator.Set{setvalidator.SizeBetween(1, maximum), setvalidator.ValueStringsAre(element)},
		}
	}
	return map[string]schema.Attribute{
		"directory_ids":   filterSet("Directory IDs to match. Accepts 1 to 10 values.", 10, validation.NonBlank),
		"resource_owners": filterSet("Resource owners to match, such as jira or confluence. Accepts 1 to 10 values.", 10, validation.NonBlank),
		"resource_ids":    filterSet("Resource ARIs to match, such as ari:cloud:confluence::site/<site-id>. Accepts 1 to 20 values.", 20, validation.NonBlank),
		"role_ids":        filterSet("Atlassian role IDs to match, such as atlassian/user. Accepts 1 to 10 values the Organization API declares.", 10, validation.Enum[generated.RoleId]()),
	}
}

func (d *userRoleAssignmentsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computedString := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Description: description, Computed: true}
	}
	attributes := roleAssignmentFilterAttributes()
	attributes["organization_id"] = schema.StringAttribute{Description: "Atlassian organization ID used in the Organization API path.", Required: true, Validators: organizationUserStringValidators}
	attributes["directory_id"] = schema.StringAttribute{Description: "Directory ID used in the Organization API path.", Required: true, Validators: organizationUserStringValidators}
	attributes["account_id"] = schema.StringAttribute{Description: "Atlassian account ID of the user.", Required: true, Validators: organizationUserStringValidators}
	attributes["role_assignments"] = schema.SetNestedAttribute{
		Description: "The user's role assignments, one entry per resource. The set is empty when none match.",
		Computed:    true,
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"resource_id":           computedString("Resource ARI the roles apply to."),
			"resource_owner":        computedString("Owner of the resource, such as jira or confluence."),
			"directory_id":          computedString("Directory mapped to the resource. Null for platform roles such as atlassian/org-admin."),
			"user_directory_status": computedString("The user's membership status in that directory: active, suspended, or no_membership. Null for platform roles."),
			"role_assignments": schema.SetNestedAttribute{
				Description: "Roles held on the resource.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"role": computedString("Atlassian role ID, such as atlassian/user."),
					"role_assignment_methods": schema.SetAttribute{
						Description: "How the role was assigned: direct (to the user), group_direct (through a group the user belongs to), or inferred.",
						Computed:    true, ElementType: types.StringType,
					},
				}},
			},
		}},
	}
	resp.Schema = schema.Schema{
		// The deprecated per-resource "roles" field is superseded by
		// roleAssignments and not exposed.
		MarkdownDescription: "Reads all pages of a user's role assignments in an Atlassian organization.\n\n## Required OAuth scopes\n\n- `read:directories:admin`\n",
		Attributes:          attributes,
	}
}

func (d *userRoleAssignmentsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *userRoleAssignmentsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var config userRoleAssignmentsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	filter, diags := roleAssignmentFilter(ctx, config.DirectoryIDs, config.ResourceOwners, config.ResourceIDs, config.RoleIDs)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	assignments, err := d.client.GetUserRoleAssignments(ctx, config.OrganizationID.ValueString(), config.DirectoryID.ValueString(), config.AccountID.ValueString(), filter)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read user role assignments", err.Error())
		return
	}
	results := make([]userRoleAssignmentModel, 0, len(assignments))
	for _, assignment := range assignments {
		roles := make([]roleAssignmentModel, 0)
		if assignment.RoleAssignments != nil {
			for _, role := range *assignment.RoleAssignments {
				methods := []string{}
				if role.RoleAssignmentMethods != nil {
					for _, method := range *role.RoleAssignmentMethods {
						methods = append(methods, string(method))
					}
				}
				methodSet, diags := types.SetValueFrom(ctx, types.StringType, methods)
				resp.Diagnostics.Append(diags...)
				model := roleAssignmentModel{Role: types.StringNull(), RoleAssignmentMethods: methodSet}
				if role.Role != nil {
					model.Role = types.StringValue(string(*role.Role))
				}
				roles = append(roles, model)
			}
		}
		roleSet, diags := types.SetValueFrom(ctx, types.ObjectType{AttrTypes: roleAssignmentAttributeTypes}, roles)
		resp.Diagnostics.Append(diags...)
		model := userRoleAssignmentModel{
			ResourceID:          nullableStringValue(assignment.ResourceId),
			ResourceOwner:       nullableStringValue(assignment.ResourceOwner),
			DirectoryID:         types.StringNull(),
			UserDirectoryStatus: types.StringNull(),
			RoleAssignments:     roleSet,
		}
		if directoryID, err := assignment.DirectoryId.Get(); err == nil {
			model.DirectoryID = types.StringValue(directoryID)
		}
		if assignment.UserDirectoryStatus != nil {
			model.UserDirectoryStatus = types.StringValue(string(*assignment.UserDirectoryStatus))
		}
		results = append(results, model)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	set, diags := types.SetValueFrom(ctx, types.ObjectType{AttrTypes: userRoleAssignmentAttributeTypes}, results)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	config.RoleAssignments = set
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func roleAssignmentFilter(ctx context.Context, directoryIDs, resourceOwners, resourceIDs, roleIDs types.Set) (organizationclient.RoleAssignmentFilter, diag.Diagnostics) {
	var filter organizationclient.RoleAssignmentFilter
	var diags diag.Diagnostics
	for _, item := range []struct {
		set    types.Set
		target *[]string
	}{
		{directoryIDs, &filter.DirectoryIDs},
		{resourceOwners, &filter.ResourceOwners},
		{resourceIDs, &filter.ResourceIDs},
		{roleIDs, &filter.RoleIDs},
	} {
		if item.set.IsNull() || item.set.IsUnknown() {
			continue
		}
		diags.Append(item.set.ElementsAs(ctx, item.target, false)...)
	}
	return filter, diags
}
