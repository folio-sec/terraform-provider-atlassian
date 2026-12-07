package apiaccess

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client"
	"github.com/folio-sec/terraform-provider-atlassian/internal/client/admin/api_access/generated"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/oapi-codegen/nullable"
)

type fakeService struct {
	accounts       []generated.ServiceAccount
	err            error
	organizationID string
}

func (f *fakeService) ListServiceAccounts(_ context.Context, organizationID string) ([]generated.ServiceAccount, error) {
	f.organizationID = organizationID
	return f.accounts, f.err
}

func pointer[T any](value T) *T { return &value }

func testAccounts() []generated.ServiceAccount {
	return []generated.ServiceAccount{
		{
			AtlassianId: "712020:one",
			Id:          "712020:one",
			Email:       pointer("one@serviceaccount.atlassian.com"),
			DisplayName: "automation",
			Picture:     nullable.NewNullableWithValue("https://avatar.test/one.png"),
			Container:   pointer("ari:cloud:platform::org/org-1"),
			Status:      "active",
		},
		{
			// Same display name as above: names are not unique.
			AtlassianId: "712020:two",
			Id:          "712020:two",
			DisplayName: "automation",
			Picture:     nullable.NewNullNullable[string](),
			Status:      "active",
		},
	}
}

func readDataSource[M any](t *testing.T, ds datasource.DataSourceWithConfigure, model M) (M, datasource.ReadResponse) {
	t.Helper()
	ctx := context.Background()
	var schemaResp datasource.SchemaResponse
	ds.Schema(ctx, datasource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("Schema() diagnostics = %v", schemaResp.Diagnostics)
	}
	configState := tfsdk.State{Raw: tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil), Schema: schemaResp.Schema}
	if diagnostics := configState.Set(ctx, &model); diagnostics.HasError() {
		t.Fatalf("build config: %v", diagnostics)
	}
	config := tfsdk.Config{Raw: configState.Raw, Schema: schemaResp.Schema}
	resp := datasource.ReadResponse{State: tfsdk.State{Raw: tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil), Schema: schemaResp.Schema}}
	ds.Read(ctx, datasource.ReadRequest{Config: config}, &resp)
	var result M
	if !resp.Diagnostics.HasError() {
		if diagnostics := resp.State.Get(ctx, &result); diagnostics.HasError() {
			t.Fatalf("read result state: %v", diagnostics)
		}
	}
	return result, resp
}

func TestServiceAccountsDataSourceRead(t *testing.T) {
	t.Parallel()
	fake := &fakeService{accounts: testAccounts()}
	ds := &serviceAccountsDataSource{client: fake}
	result, resp := readDataSource(t, ds, serviceAccountsDataSourceModel{
		OrganizationID:  types.StringValue("org-1"),
		ServiceAccounts: types.SetUnknown(types.ObjectType{AttrTypes: serviceAccountAttributeTypes}),
	})
	if resp.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics = %v", resp.Diagnostics)
	}
	if fake.organizationID != "org-1" {
		t.Errorf("organization ID = %q, want org-1", fake.organizationID)
	}
	var accounts []serviceAccountModel
	if diagnostics := result.ServiceAccounts.ElementsAs(context.Background(), &accounts, false); diagnostics.HasError() {
		t.Fatalf("decode service_accounts: %v", diagnostics)
	}
	if len(accounts) != 2 {
		t.Fatalf("len(service_accounts) = %d, want 2 (same-named accounts are distinct)", len(accounts))
	}
	byID := map[string]serviceAccountModel{}
	for _, account := range accounts {
		byID[account.ID.ValueString()] = account
	}
	one, two := byID["712020:one"], byID["712020:two"]
	if one.Email.ValueString() != "one@serviceaccount.atlassian.com" || one.Picture.ValueString() != "https://avatar.test/one.png" ||
		one.Container.ValueString() != "ari:cloud:platform::org/org-1" || one.Status.ValueString() != "active" {
		t.Errorf("first account = %#v", one)
	}
	if !two.Email.IsNull() || !two.Picture.IsNull() || !two.Container.IsNull() {
		t.Errorf("second account = %#v, want absent fields null", two)
	}
}

func TestServiceAccountsDataSourceReadEmpty(t *testing.T) {
	t.Parallel()
	ds := &serviceAccountsDataSource{client: &fakeService{accounts: []generated.ServiceAccount{}}}
	result, resp := readDataSource(t, ds, serviceAccountsDataSourceModel{
		OrganizationID:  types.StringValue("org-1"),
		ServiceAccounts: types.SetUnknown(types.ObjectType{AttrTypes: serviceAccountAttributeTypes}),
	})
	if resp.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics = %v", resp.Diagnostics)
	}
	if result.ServiceAccounts.IsNull() || len(result.ServiceAccounts.Elements()) != 0 {
		t.Fatalf("service_accounts = %#v, want an empty set", result.ServiceAccounts)
	}
}

func TestServiceAccountsDataSourceReadError(t *testing.T) {
	t.Parallel()
	ds := &serviceAccountsDataSource{client: &fakeService{err: errors.New("boom")}}
	_, resp := readDataSource(t, ds, serviceAccountsDataSourceModel{
		OrganizationID:  types.StringValue("org-1"),
		ServiceAccounts: types.SetUnknown(types.ObjectType{AttrTypes: serviceAccountAttributeTypes}),
	})
	if !resp.Diagnostics.HasError() {
		t.Fatal("Read() did not report the list error")
	}
}

func singularModel(id string) serviceAccountDataSourceModel {
	return serviceAccountDataSourceModel{
		OrganizationID:   types.StringValue("org-1"),
		ServiceAccountID: types.StringValue(id),
		ID:               types.StringUnknown(),
		Email:            types.StringUnknown(),
		DisplayName:      types.StringUnknown(),
		Picture:          types.StringUnknown(),
		Container:        types.StringUnknown(),
		Status:           types.StringUnknown(),
	}
}

func TestServiceAccountDataSourceRead(t *testing.T) {
	t.Parallel()
	ds := &serviceAccountDataSource{client: &fakeService{accounts: testAccounts()}}
	result, resp := readDataSource(t, ds, singularModel("712020:two"))
	if resp.Diagnostics.HasError() {
		t.Fatalf("Read() diagnostics = %v", resp.Diagnostics)
	}
	if result.ID.ValueString() != "712020:two" || result.ServiceAccountID.ValueString() != "712020:two" || result.DisplayName.ValueString() != "automation" {
		t.Errorf("result = %#v", result)
	}
	if !result.Email.IsNull() || !result.Picture.IsNull() {
		t.Errorf("result = %#v, want absent fields null", result)
	}
}

func TestServiceAccountDataSourceReadErrors(t *testing.T) {
	t.Parallel()
	duplicated := append(testAccounts(), testAccounts()[0])
	tests := []struct {
		name    string
		service *fakeService
		id      string
		want    string
	}{
		{name: "unknown id", service: &fakeService{accounts: testAccounts()}, id: "712020:missing", want: "no service account"},
		{name: "duplicate id", service: &fakeService{accounts: duplicated}, id: "712020:one", want: "2 service accounts"},
		{name: "list error", service: &fakeService{err: errors.New("boom")}, id: "712020:one", want: "boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ds := &serviceAccountDataSource{client: tt.service}
			_, resp := readDataSource(t, ds, singularModel(tt.id))
			if !resp.Diagnostics.HasError() {
				t.Fatal("Read() did not report an error")
			}
			if detail := resp.Diagnostics.Errors()[0].Detail(); !strings.Contains(detail, tt.want) {
				t.Errorf("error detail = %q, want it to mention %q", detail, tt.want)
			}
		})
	}
}

func TestConfigureWithoutAdminAPI(t *testing.T) {
	t.Parallel()
	for _, ds := range []datasource.DataSourceWithConfigure{&serviceAccountsDataSource{}, &serviceAccountDataSource{}} {
		var resp datasource.ConfigureResponse
		ds.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: &client.Client{}}, &resp)
		if !resp.Diagnostics.HasError() {
			t.Errorf("%T.Configure() without the Admin API did not report an error", ds)
		}
	}
}

func TestReadWithoutProviderData(t *testing.T) {
	t.Parallel()
	_, resp := readDataSource(t, &serviceAccountsDataSource{}, serviceAccountsDataSourceModel{
		OrganizationID:  types.StringValue("org-1"),
		ServiceAccounts: types.SetUnknown(types.ObjectType{AttrTypes: serviceAccountAttributeTypes}),
	})
	if !resp.Diagnostics.HasError() {
		t.Error("serviceAccountsDataSource.Read() without a client did not report an error")
	}
	_, resp = readDataSource(t, &serviceAccountDataSource{}, singularModel("712020:one"))
	if !resp.Diagnostics.HasError() {
		t.Error("serviceAccountDataSource.Read() without a client did not report an error")
	}
}
