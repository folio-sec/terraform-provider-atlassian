// Package apiaccess implements the Terraform data sources for the Atlassian
// API Access API.
package apiaccess

import (
	"context"
	"fmt"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client"
	apiaccessclient "github.com/folio-sec/terraform-provider-atlassian/internal/client/admin/api_access"
	"github.com/folio-sec/terraform-provider-atlassian/internal/client/admin/api_access/generated"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// pagingLimitation is part of both descriptions because both data sources read
// the whole list, so both fail the same way.
const pagingLimitation = " The provider does not follow pagination for this API: if the response announces another page, or its total disagrees with the accounts it returns, the read fails rather than returning a partial list."

const requiredScopes = "\n\n## Required OAuth scopes\n\n- `read:service-accounts:admin`\n"

type serviceAccountsService interface {
	ListServiceAccounts(context.Context, string) ([]generated.ServiceAccount, error)
}

// serviceAccountModel holds the fields listServiceAccounts returns.
//
// atlassianId is not exposed separately: the specification defines it as the
// same value as id, and every item measured on 2026-09-24 agreed. description
// and createdById are declared by the specification but were absent from every
// listed item measured on 2026-09-24 (description is returned only by the
// update operation), so exposing them would publish attributes that are always
// null. updatedAt is declared as the time the account was last updated, but on
// 2026-12-07 every read returned the current time (two reads in one plan
// differed by milliseconds, and repeated plans tracked the wall clock), so it
// is not exposed: it would change on every refresh and say nothing about the
// account.
type serviceAccountModel struct {
	ID          types.String `tfsdk:"id"`
	Email       types.String `tfsdk:"email"`
	DisplayName types.String `tfsdk:"display_name"`
	Picture     types.String `tfsdk:"picture"`
	Container   types.String `tfsdk:"container"`
	Status      types.String `tfsdk:"status"`
}

var serviceAccountAttributeTypes = map[string]attr.Type{
	"id":           types.StringType,
	"email":        types.StringType,
	"display_name": types.StringType,
	"picture":      types.StringType,
	"container":    types.StringType,
	"status":       types.StringType,
}

func serviceAccountAttributes(idDescription string) map[string]schema.Attribute {
	computedString := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Description: description, Computed: true}
	}
	return map[string]schema.Attribute{
		"id":           computedString(idDescription),
		"email":        computedString("Email address of the service account."),
		"display_name": computedString("Display name of the service account. Display names are not unique within an organization."),
		"picture":      computedString("URL of the service account's avatar image."),
		"container":    computedString("ARI of the organization the service account belongs to, such as ari:cloud:platform::org/<organization-id>."),
		"status":       computedString("Status of the service account."),
	}
}

func newServiceAccountModel(account generated.ServiceAccount) serviceAccountModel {
	model := serviceAccountModel{
		ID:          types.StringValue(account.Id),
		Email:       types.StringPointerValue(account.Email),
		DisplayName: types.StringValue(account.DisplayName),
		Picture:     types.StringNull(),
		Container:   types.StringPointerValue(account.Container),
		Status:      types.StringValue(account.Status),
	}
	if picture, err := account.Picture.Get(); err == nil {
		model.Picture = types.StringValue(picture)
	}
	return model
}

// requireClient reports an error when the provider left its data unset, which
// it does while admin_api_key or another provider argument is still unknown.
// A data source result cannot be left unknown, so the read fails instead of
// calling through a nil client.
func requireClient(client serviceAccountsService, diagnostics *diag.Diagnostics) bool {
	if client != nil {
		return true
	}
	diagnostics.AddError("Provider is not configured", "The provider configuration is not known yet, so the API Access API cannot be read. Make the provider arguments known before this data source is read.")
	return false
}

func configureService(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) serviceAccountsService {
	atlassianClient, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *client.Client, got %T", req.ProviderData))
		return nil
	}
	if atlassianClient.APIAccess == nil {
		resp.Diagnostics.AddError("Admin API is not configured", "Set admin_api_key or ATLASSIAN_ADMIN_API_KEY to use API Access data sources.")
		return nil
	}
	return atlassianClient.APIAccess
}

var organizationIDAttribute = schema.StringAttribute{
	Description: "Atlassian organization ID used in the API Access API path.",
	Required:    true,
	Validators:  []validator.String{validation.NonBlank},
}

var _ datasource.DataSourceWithConfigure = &serviceAccountsDataSource{}

type serviceAccountsDataSource struct {
	client serviceAccountsService
}

type serviceAccountsDataSourceModel struct {
	OrganizationID  types.String `tfsdk:"organization_id"`
	ServiceAccounts types.Set    `tfsdk:"service_accounts"`
}

func NewServiceAccountsDataSource() datasource.DataSource {
	return &serviceAccountsDataSource{}
}

// Compile-time check that the concrete client satisfies the interface the
// data sources use, so tests can substitute a fake.
var _ serviceAccountsService = (*apiaccessclient.Service)(nil)

func (d *serviceAccountsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service_accounts"
}

func (d *serviceAccountsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists every service account in an Atlassian organization. The API offers no filters, so every account is returned." + pagingLimitation + requiredScopes,
		Attributes: map[string]schema.Attribute{
			"organization_id": organizationIDAttribute,
			"service_accounts": schema.SetNestedAttribute{
				Description:  "Every service account in the organization. The set is empty when the organization has none.",
				Computed:     true,
				NestedObject: schema.NestedAttributeObject{Attributes: serviceAccountAttributes("Service account ID, which is also its Atlassian account ID.")},
			},
		},
	}
}

func (d *serviceAccountsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	if service := configureService(req, resp); service != nil {
		d.client = service
	}
}

func (d *serviceAccountsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config serviceAccountsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !requireClient(d.client, &resp.Diagnostics) {
		return
	}
	accounts, err := d.client.ListServiceAccounts(ctx, config.OrganizationID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to list service accounts", err.Error())
		return
	}
	set, diags := serviceAccountsSet(accounts)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	config.ServiceAccounts = set
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func serviceAccountsSet(accounts []generated.ServiceAccount) (types.Set, diag.Diagnostics) {
	elementType := types.ObjectType{AttrTypes: serviceAccountAttributeTypes}
	elements := make([]attr.Value, 0, len(accounts))
	var diags diag.Diagnostics
	for _, account := range accounts {
		model := newServiceAccountModel(account)
		object, objectDiags := types.ObjectValue(serviceAccountAttributeTypes, map[string]attr.Value{
			"id":           model.ID,
			"email":        model.Email,
			"display_name": model.DisplayName,
			"picture":      model.Picture,
			"container":    model.Container,
			"status":       model.Status,
		})
		diags.Append(objectDiags...)
		elements = append(elements, object)
	}
	if diags.HasError() {
		return types.SetNull(elementType), diags
	}
	set, setDiags := types.SetValue(elementType, elements)
	diags.Append(setDiags...)
	return set, diags
}
