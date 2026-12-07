// Package providerdata reports an operation that runs before the provider has
// a client.
package providerdata

import "github.com/hashicorp/terraform-plugin-framework/diag"

// AddNotConfiguredError is for operations called while the provider's data is
// unset, which happens when a provider argument is still unknown at plan time.
func AddNotConfiguredError(diagnostics *diag.Diagnostics) {
	diagnostics.AddError(
		"Provider is not configured",
		"A provider argument is not known yet, so the Atlassian API cannot be reached. Apply the resources the provider arguments depend on first.",
	)
}
