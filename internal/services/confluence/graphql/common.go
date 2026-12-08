package graphql

import (
	"context"
	"fmt"
	"strings"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client"
	gqlclient "github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence/graphql"
	"github.com/folio-sec/terraform-provider-atlassian/internal/docs"
	"github.com/folio-sec/terraform-provider-atlassian/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// undocumentedAPI and unscopedTokenOnly follow the summary of every
// description in this package, because the fields behind these types are
// outside Atlassian's documented APIs and accept only one credential.
var (
	undocumentedAPI   = docs.Callout{Sigil: docs.Warning, Label: "Undocumented API", Text: "This uses the Atlassian GraphQL gateway, because the Confluence REST API has no operation for it. Atlassian does not document these GraphQL fields, so their behavior may change without notice."}
	unscopedTokenOnly = docs.Callout{Sigil: docs.Warning, Label: "Unscoped API token only", Text: "This works only with `basic_auth` and an unscoped API token. Every field requires the `confluence:atlassian-external` scope, which a service account or a scoped API token cannot be granted, so those configurations fail before any request is sent. Reading and writing need the same scope, so `terraform plan` needs a token that can also write."}
)

// writeOnce is shared by the resources: how a change is sent and confirmed.
var writeOnce = docs.Callout{Sigil: docs.Warning, Label: "Note", Text: "Each change is sent once; it is resent only after an HTTP 429 response, which the site returns before applying anything. The change is then confirmed by reading the setting back, even when the response does not settle whether it was applied. If that read cannot confirm the requested value, the apply fails, and the next refresh records what the site actually holds."}

// scopesNote closes every description: each field used here declares the same
// single scope.
const scopesNote = "\n\n## Required OAuth scopes\n\n- `confluence:atlassian-external`\n"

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
	return NewService(gqlclient.New(atlassianClient.Confluence))
}

// errOrSucceeded describes a mutation's outcome for a confirmation error: the
// error it returned, which did not settle whether it was applied, or that it
// reported success.
func errOrSucceeded(err error) string {
	if err != nil {
		return fmt.Sprintf("the mutation returned an error that does not settle whether it was applied (%s)", err)
	}
	return "the mutation reported success"
}

// importSingleKey imports a resource identified by one attribute, given either
// as the string ID or as the identity attribute of the same name. The value is
// validated with the attribute's own validators.
func importSingleKey[T any](ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse, attribute string, validators []validator.String, identity func(types.String) T, fromIdentity func(T) types.String) {
	var value types.String
	switch {
	case req.ID != "":
		value = types.StringValue(strings.TrimSpace(req.ID))
	case req.Identity != nil:
		var given T
		resp.Diagnostics.Append(req.Identity.Get(ctx, &given)...)
		if resp.Diagnostics.HasError() {
			return
		}
		value = types.StringValue(strings.TrimSpace(fromIdentity(given).ValueString()))
	default:
		resp.Diagnostics.AddError("Invalid import identifier", "Expected either a string ID or a resource identity.")
		return
	}
	resp.Diagnostics.Append(validation.RunString(ctx, path.Root(attribute), value, validators)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(attribute), value)...)
	resp.Diagnostics.Append(resp.Identity.Set(ctx, identity(value))...)
}
