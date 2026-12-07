// Package audit implements the Confluence audit log settings: the retention
// period of audit records, read and written through the v1 audit API.
package audit

import (
	"context"
	"fmt"
	"math"
	"net/http"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence"
	v1gen "github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence/v1/generated"
)

const retentionPath = "/wiki/rest/api/audit/retention"

// RetentionPeriod is the Terraform-facing model of v1 RetentionPeriod.
type RetentionPeriod struct {
	Number int64
	Units  string
}

// Service implements the audit operations on top of the generated v1 client.
type Service struct {
	client *confluence.Client
}

// NewService wraps a configured Confluence transport.
func NewService(client *confluence.Client) *Service {
	return &Service{client: client}
}

// GetRetentionPeriod reads the retention period of the site's audit records.
func (s *Service) GetRetentionPeriod(ctx context.Context) (RetentionPeriod, error) {
	const operation = "get audit retention period"
	v1, err := s.client.V1(ctx)
	if err != nil {
		return RetentionPeriod{}, fmt.Errorf("%s: %w", operation, err)
	}
	resp, err := v1.GetRetentionPeriodWithResponse(ctx)
	if err != nil {
		return RetentionPeriod{}, fmt.Errorf("%s: %w", operation, err)
	}
	if err := confluence.CheckResponse(http.MethodGet, retentionPath, resp.StatusCode(), resp.Body); err != nil {
		return RetentionPeriod{}, fmt.Errorf("%s: %w", operation, err)
	}
	if resp.JSON200 == nil {
		return RetentionPeriod{}, fmt.Errorf("%s: API returned an invalid success response", operation)
	}
	return RetentionPeriod{Number: int64(resp.JSON200.Number), Units: string(resp.JSON200.Units)}, nil
}

// SetRetentionPeriod replaces the retention period. Setting the same period
// again is idempotent, so the request keeps the transport's normal retry
// policy; the caller confirms the result with a read.
func (s *Service) SetRetentionPeriod(ctx context.Context, period RetentionPeriod) error {
	const operation = "set audit retention period"
	if period.Number < math.MinInt32 || period.Number > math.MaxInt32 {
		return fmt.Errorf("%s: number %d does not fit the API's 32-bit integer", operation, period.Number)
	}
	v1, err := s.client.V1(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	body := v1gen.SetRetentionPeriodJSONRequestBody{Number: int32(period.Number), Units: v1gen.RetentionPeriodUnits(period.Units)}
	resp, err := v1.SetRetentionPeriodWithResponse(ctx, body)
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	if err := confluence.CheckResponse(http.MethodPut, retentionPath, resp.StatusCode(), resp.Body); err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return nil
}
