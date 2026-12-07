package space

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence"
	v2gen "github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence/v2/generated"
)

// ClassificationLevel is the Terraform-facing model of v2 ClassificationLevel.
type ClassificationLevel struct {
	ID          string
	Name        string
	Description string
	Guideline   string
	Status      string
	Color       string
	Order       *float64
}

func spaceDefaultClassificationLevelPath(spaceID string) string {
	return "/spaces/" + url.PathEscape(spaceID) + "/classification-level/default"
}

// GetSpaceDefaultClassificationLevel reads the default classification level
// of a space. The API answers 404 both when no default is set and when the
// site is not entitled to data classification; the caller sees an
// HTTPError either way.
func (s *Service) GetSpaceDefaultClassificationLevel(ctx context.Context, spaceID string) (ClassificationLevel, error) {
	const operation = "get space default classification level"
	v2, err := s.client.V2(ctx)
	if err != nil {
		return ClassificationLevel{}, fmt.Errorf("%s: %w", operation, err)
	}
	resp, err := v2.GetSpaceDefaultClassificationLevelWithResponse(ctx, spaceID)
	if err != nil {
		return ClassificationLevel{}, fmt.Errorf("%s: %w", operation, err)
	}
	if err := confluence.CheckResponse(http.MethodGet, spaceDefaultClassificationLevelPath(spaceID), resp.StatusCode(), resp.Body); err != nil {
		return ClassificationLevel{}, fmt.Errorf("%s: %w", operation, err)
	}
	if resp.JSON200 == nil {
		return ClassificationLevel{}, fmt.Errorf("%s: API returned an invalid success response", operation)
	}
	level, err := classificationLevelFromGenerated(*resp.JSON200)
	if err != nil {
		return ClassificationLevel{}, fmt.Errorf("%s: %w", operation, err)
	}
	return level, nil
}

// PutSpaceDefaultClassificationLevel sets the default classification level of
// a space. Setting the same level again is idempotent, so the request keeps
// the transport's normal retry policy; the caller confirms it with a read.
func (s *Service) PutSpaceDefaultClassificationLevel(ctx context.Context, spaceID, levelID string) error {
	const operation = "put space default classification level"
	v2, err := s.client.V2(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w: %w", operation, ErrRequestNotSent, err)
	}
	resp, err := v2.PutSpaceDefaultClassificationLevelWithResponse(ctx, spaceID, v2gen.PutSpaceDefaultClassificationLevelJSONRequestBody{Id: levelID})
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	if err := confluence.CheckResponse(http.MethodPut, spaceDefaultClassificationLevelPath(spaceID), resp.StatusCode(), resp.Body); err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return nil
}

// DeleteSpaceDefaultClassificationLevel removes the default classification
// level of a space. Removing it again leaves the same result, so the request
// keeps the transport's normal retry policy.
func (s *Service) DeleteSpaceDefaultClassificationLevel(ctx context.Context, spaceID string) error {
	const operation = "delete space default classification level"
	v2, err := s.client.V2(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w: %w", operation, ErrRequestNotSent, err)
	}
	resp, err := v2.DeleteSpaceDefaultClassificationLevelWithResponse(ctx, spaceID)
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	if err := confluence.CheckResponse(http.MethodDelete, spaceDefaultClassificationLevelPath(spaceID), resp.StatusCode(), resp.Body); err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return nil
}

// classificationLevelFromGenerated converts a generated classification level.
// Only the id is required: every other field is optional in the
// specification.
func classificationLevelFromGenerated(row v2gen.ClassificationLevel) (ClassificationLevel, error) {
	if row.Id == nil {
		return ClassificationLevel{}, fmt.Errorf("classification level omitted id")
	}
	level := ClassificationLevel{ID: *row.Id}
	if row.Order != nil {
		order := float64(*row.Order)
		level.Order = &order
	}
	if row.Name != nil {
		level.Name = *row.Name
	}
	if row.Description != nil {
		level.Description = *row.Description
	}
	if row.Guideline != nil {
		level.Guideline = *row.Guideline
	}
	if row.Status != nil {
		level.Status = string(*row.Status)
	}
	if row.Color != nil {
		level.Color = string(*row.Color)
	}
	return level, nil
}

// GetClassificationLevels reads every classification level of the site. The
// operation is not paginated.
func (s *Service) GetClassificationLevels(ctx context.Context) ([]ClassificationLevel, error) {
	const operation = "get classification levels"
	v2, err := s.client.V2(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	resp, err := v2.GetClassificationLevelsWithResponse(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	if err := confluence.CheckResponse(http.MethodGet, "/classification-levels", resp.StatusCode(), resp.Body); err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	if resp.JSON200 == nil {
		return nil, fmt.Errorf("%s: API returned an invalid success response", operation)
	}
	levels := make([]ClassificationLevel, 0, len(*resp.JSON200))
	for _, row := range *resp.JSON200 {
		level, err := classificationLevelFromGenerated(row)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", operation, err)
		}
		levels = append(levels, level)
	}
	return levels, nil
}
