// Package providerdata is shared by data sources and resources that need the
// provider's client.
package providerdata

import "github.com/hashicorp/terraform-plugin-framework/diag"

// AddNotConfiguredError reports that provider data is unset because a provider
// argument is still unknown.
func AddNotConfiguredError(diagnostics *diag.Diagnostics) {
	diagnostics.AddError(
		"Provider is not configured",
		"A provider argument is not known yet, so the Atlassian API cannot be reached. Apply the resources the provider arguments depend on first.",
	)
}
