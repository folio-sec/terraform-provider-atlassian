package audit

import (
	"context"
	"fmt"
	"math"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client"
	"github.com/folio-sec/terraform-provider-atlassian/internal/providerdata"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dsschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// retentionUnits is the RetentionPeriod.units enum.
var retentionUnits = []string{
	"NANOS", "MICROS", "MILLIS", "SECONDS", "MINUTES", "HOURS", "HALF_DAYS", "DAYS",
	"WEEKS", "MONTHS", "YEARS", "DECADES", "CENTURIES", "MILLENNIA", "ERAS", "FOREVER",
}

const (
	numberDescription = "Number of units in the retention period."
	unitsDescription  = "Unit of time the retention period is measured in, such as `DAYS`, `MONTHS`, or `YEARS`."
)

var (
	_ resource.Resource                = &retentionPeriodResource{}
	_ resource.ResourceWithImportState = &retentionPeriodResource{}
	_ datasource.DataSource            = &retentionPeriodDataSource{}
)

type retentionPeriodModel struct {
	Number types.Int64  `tfsdk:"number"`
	Units  types.String `tfsdk:"units"`
}

func retentionPeriodState(period RetentionPeriod) retentionPeriodModel {
	return retentionPeriodModel{Number: types.Int64Value(period.Number), Units: types.StringValue(period.Units)}
}

func configuredService(providerData any, diagnostics *diag.Diagnostics) *Service {
	if providerData == nil {
		return nil
	}
	atlassianClient, ok := providerData.(*client.Client)
	if !ok {
		diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *client.Client, got %T", providerData))
		return nil
	}
	if atlassianClient.Confluence == nil {
		diagnostics.AddError("Confluence is not configured", "Set site_url plus basic_auth or service_account to use Confluence resources and data sources.")
		return nil
	}
	return NewService(atlassianClient.Confluence)
}

type retentionPeriodResource struct{ client *Service }

// NewRetentionPeriodResource returns the Confluence audit retention period
// resource.
func NewRetentionPeriodResource() resource.Resource { return &retentionPeriodResource{} }

func (r *retentionPeriodResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_audit_retention_period"
}

func (r *retentionPeriodResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages how long the Confluence site keeps its audit records. The site has a single retention period, so declare this resource at most once per site.\n\n" +
			"The API allows a period of at most 1 year: a live site accepted 1 `YEARS` and rejected 2 `YEARS` with `400 Invalid retention period`. The Confluence admin UI offers only `DAYS`, `MONTHS`, and `YEARS` with a number of at least 1.\n\n" +
			"Confluence has no operation that resets the retention period, so destroying this resource only removes it from Terraform state and leaves the period as it is. Import it with any ID, for example `retention`.\n\n" +
			"## Required OAuth scopes\n\n- `read:audit-log:confluence`\n- `write:audit-log:confluence`\n",
		Attributes: map[string]schema.Attribute{
			"number": schema.Int64Attribute{
				Description: numberDescription,
				Required:    true,
				// The API declares a 32-bit integer and no narrower range.
				Validators: []validator.Int64{int64validator.Between(math.MinInt32, math.MaxInt32)},
			},
			"units": schema.StringAttribute{
				Description: unitsDescription,
				Required:    true,
				Validators:  []validator.String{stringvalidator.OneOf(retentionUnits...)},
			},
		},
	}
}

func (r *retentionPeriodResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = configuredService(req.ProviderData, &resp.Diagnostics)
}

func (r *retentionPeriodResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan retentionPeriodModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	next, diagnostics := r.set(ctx, plan)
	resp.Diagnostics.Append(diagnostics...)
	if next.Number.IsUnknown() || next.Units.IsUnknown() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

func (r *retentionPeriodResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	var plan retentionPeriodModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	next, diagnostics := r.set(ctx, plan)
	resp.Diagnostics.Append(diagnostics...)
	if next.Number.IsUnknown() || next.Units.IsUnknown() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

// unreadRetentionPeriod is what set returns when no period was read back, so
// callers write no state.
var unreadRetentionPeriod = retentionPeriodModel{Number: types.Int64Unknown(), Units: types.StringUnknown()}

// set writes the period and confirms it with a read. Create and Update share
// it because the API has one write operation for both.
func (r *retentionPeriodResource) set(ctx context.Context, plan retentionPeriodModel) (retentionPeriodModel, diag.Diagnostics) {
	var diagnostics diag.Diagnostics
	if r.client == nil {
		providerdata.AddNotConfiguredError(&diagnostics)
		return unreadRetentionPeriod, diagnostics
	}
	want := RetentionPeriod{Number: plan.Number.ValueInt64(), Units: plan.Units.ValueString()}
	if err := r.client.SetRetentionPeriod(ctx, want); err != nil {
		diagnostics.AddError("Unable to set Confluence audit retention period", err.Error())
		return unreadRetentionPeriod, diagnostics
	}
	current, err := r.client.GetRetentionPeriod(ctx)
	if err != nil {
		diagnostics.AddError("Unable to confirm Confluence audit retention period", err.Error())
		return unreadRetentionPeriod, diagnostics
	}
	// The comparison is exact. Whether Confluence normalises a period, for
	// example storing 12 MONTHS as 1 YEARS, is unverified; if it does, the
	// mismatch is reported here instead of becoming a perpetual diff.
	if current != want {
		diagnostics.AddError(
			"Confluence audit retention period differs from the configuration",
			fmt.Sprintf("Confluence accepted %d %s, and a read afterwards returned %d %s. The site now uses the period that was read, and Terraform recorded it in state.", want.Number, want.Units, current.Number, current.Units),
		)
	}
	return retentionPeriodState(current), diagnostics
}

func (r *retentionPeriodResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	current, err := r.client.GetRetentionPeriod(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence audit retention period", err.Error())
		return
	}
	next := retentionPeriodState(current)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

// Delete leaves the retention period in place, because Confluence has no
// operation that resets it.
func (r *retentionPeriodResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
}

// ImportState ignores the ID: the site has one retention period, which the
// read after import fills in.
func (r *retentionPeriodResource) ImportState(ctx context.Context, _ resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("number"), types.Int64Null())...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("units"), types.StringNull())...)
}

type retentionPeriodDataSource struct{ client *Service }

// NewRetentionPeriodDataSource returns the Confluence audit retention period
// data source.
func NewRetentionPeriodDataSource() datasource.DataSource { return &retentionPeriodDataSource{} }

func (d *retentionPeriodDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_confluence_audit_retention_period"
}

func (d *retentionPeriodDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dsschema.Schema{
		MarkdownDescription: "Reads how long the Confluence site keeps its audit records.\n\n## Required OAuth scopes\n\n- `read:audit-log:confluence`\n",
		Attributes: map[string]dsschema.Attribute{
			"number": dsschema.Int64Attribute{Description: numberDescription, Computed: true},
			"units":  dsschema.StringAttribute{Description: unitsDescription, Computed: true},
		},
	}
}

func (d *retentionPeriodDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = configuredService(req.ProviderData, &resp.Diagnostics)
}

func (d *retentionPeriodDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.client == nil {
		providerdata.AddNotConfiguredError(&resp.Diagnostics)
		return
	}
	current, err := d.client.GetRetentionPeriod(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read Confluence audit retention period", err.Error())
		return
	}
	state := retentionPeriodState(current)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
