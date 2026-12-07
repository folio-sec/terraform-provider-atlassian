package providerdata

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

func TestAddNotConfiguredError(t *testing.T) {
	t.Parallel()
	var diagnostics diag.Diagnostics
	AddNotConfiguredError(&diagnostics)
	if diagnostics.ErrorsCount() != 1 {
		t.Fatalf("errors = %d, want 1", diagnostics.ErrorsCount())
	}
}
