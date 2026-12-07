package audit

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const route = "/wiki/rest/api/audit/retention"

func TestRetentionPeriodCreateConfirmsRead(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		readBody string
		wantErr  bool
	}{
		"matching read":  {readBody: `{"number":90,"units":"DAYS"}`},
		"different read": {readBody: `{"number":1,"units":"YEARS"}`, wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			var mu sync.Mutex
			var sent []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "PUT " + route:
					mu.Lock()
					sent = append(sent, string(body))
					mu.Unlock()
					_, _ = w.Write(body)
				case "GET " + route:
					_, _ = w.Write([]byte(tt.readBody))
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusTeapot)
				}
			}))
			t.Cleanup(server.Close)
			c, err := confluence.New(confluence.Config{Mode: confluence.AuthBasic, SiteURL: server.URL, Email: "user@example.com", APIToken: "token"})
			if err != nil {
				t.Fatalf("confluence.New() error = %v", err)
			}
			subject := &retentionPeriodResource{client: NewService(c)}
			var schemaResp resource.SchemaResponse
			subject.Schema(ctx, resource.SchemaRequest{}, &schemaResp)
			objectType := schemaResp.Schema.Type().TerraformType(ctx)
			plan := tfsdk.State{Schema: schemaResp.Schema, Raw: tftypes.NewValue(objectType, nil)}
			if diags := plan.Set(ctx, &retentionPeriodModel{Number: types.Int64Value(90), Units: types.StringValue("DAYS")}); diags.HasError() {
				t.Fatalf("plan.Set() = %v", diags)
			}
			resp := &resource.CreateResponse{State: tfsdk.State{Schema: schemaResp.Schema, Raw: tftypes.NewValue(objectType, nil)}}
			subject.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(plan)}, resp)

			if resp.Diagnostics.HasError() != tt.wantErr {
				t.Fatalf("diagnostics = %v, wantErr %v", resp.Diagnostics, tt.wantErr)
			}
			if len(sent) != 1 || sent[0] != `{"number":90,"units":"DAYS"}` {
				t.Errorf("PUT bodies = %q", sent)
			}
			// The period read back is recorded even when it differs, because
			// the write has already changed the site.
			var got retentionPeriodModel
			resp.Diagnostics.Append(resp.State.Get(ctx, &got)...)
			want := map[bool]string{false: "90 DAYS", true: "1 YEARS"}[tt.wantErr]
			if fmt.Sprintf("%d %s", got.Number.ValueInt64(), got.Units.ValueString()) != want {
				t.Errorf("state = %v %v, want %s", got.Number, got.Units, want)
			}
		})
	}
}
