package apiaccess

import (
	"context"
	"fmt"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client/admin/api_access/generated"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSourceWithConfigure = &serviceAccountDataSource{}

type serviceAccountDataSource struct {
	client serviceAccountsService
}

type serviceAccountDataSourceModel struct {
	OrganizationID   types.String `tfsdk:"organization_id"`
	ServiceAccountID types.String `tfsdk:"service_account_id"`
	ID               types.String `tfsdk:"id"`
	Email            types.String `tfsdk:"email"`
	DisplayName      types.String `tfsdk:"display_name"`
	Picture          types.String `tfsdk:"picture"`
	Container        types.String `tfsdk:"container"`
	Status           types.String `tfsdk:"status"`
}

func NewServiceAccountDataSource() datasource.DataSource {
	return &serviceAccountDataSource{}
}

func (d *serviceAccountDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service_account"
}

func (d *serviceAccountDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attributes := serviceAccountAttributes("Data source ID, equal to the service account ID.")
	attributes["organization_id"] = organizationIDAttribute
	attributes["service_account_id"] = schema.StringAttribute{
		Description: "ID of the service account to read, which is also its Atlassian account ID.",
		Required:    true,
		Validators:  []validator.String{validation.NonBlank},
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Retrieves one service account in an Atlassian organization by its ID. An ID that matches no service account is an error. The API has no single-account read, so the account is found in the organization's service account list." + pagingLimitation + requiredScopes,
		Attributes:          attributes,
	}
}

func (d *serviceAccountDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	if service := configureService(req, resp); service != nil {
		d.client = service
	}
}

func (d *serviceAccountDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config serviceAccountDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The API Access API has no operation that reads one service account, so
	// the account is picked out of listServiceAccounts by ID. Display names are
	// not unique, so ID is the only lookup key offered.
	if !requireClient(d.client, &resp.Diagnostics) {
		return
	}
	accounts, err := d.client.ListServiceAccounts(ctx, config.OrganizationID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read service account", err.Error())
		return
	}
	account, err := findServiceAccount(accounts, config.ServiceAccountID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read service account", err.Error())
		return
	}
	model := newServiceAccountModel(account)
	config.ID = model.ID
	config.Email = model.Email
	config.DisplayName = model.DisplayName
	config.Picture = model.Picture
	config.Container = model.Container
	config.Status = model.Status
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

// findServiceAccount relies on the client having rejected a list that repeats
// an ID, so the first match is the only one.
func findServiceAccount(accounts []generated.ServiceAccount, id string) (generated.ServiceAccount, error) {
	for _, account := range accounts {
		if account.Id == id {
			return account, nil
		}
	}
	return generated.ServiceAccount{}, fmt.Errorf("no service account with ID %q exists in the organization", id)
}
