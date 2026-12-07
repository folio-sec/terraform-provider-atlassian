package space

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence"
	v1gen "github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence/v1/generated"
	"github.com/oapi-codegen/nullable"
)

// SpaceSettings is the Terraform-facing model of v1 SpaceSettings. ContentMode
// is nil when the response omits it.
type SpaceSettings struct {
	RouteOverrideEnabled bool
	ContentMode          *string
	Editor               *SpaceEditorSettings
}

// SpaceEditorSettings is the read-only editor object of v1 SpaceSettings.
type SpaceEditorSettings struct {
	Page     string
	Blogpost string
	Default  string
}

// UpdateSpaceSettingsRequest models v1 SpaceSettingsUpdate. A nil field is
// omitted from the request; Confluence then resets that setting rather than
// keeping it, so callers send every setting they want to keep.
type UpdateSpaceSettingsRequest struct {
	RouteOverrideEnabled *bool
	ContentMode          *string
}

func spaceSettingsPath(spaceKey string) string {
	return "/wiki/rest/api/space/" + url.PathEscape(spaceKey) + "/settings"
}

// GetSpaceSettings reads the settings of the space identified by key.
func (s *Service) GetSpaceSettings(ctx context.Context, spaceKey string) (SpaceSettings, error) {
	const operation = "get space settings"
	v1, err := s.client.V1(ctx)
	if err != nil {
		return SpaceSettings{}, fmt.Errorf("%s: %w", operation, err)
	}
	resp, err := v1.GetSpaceSettingsWithResponse(ctx, spaceKey)
	if err != nil {
		return SpaceSettings{}, fmt.Errorf("%s: %w", operation, err)
	}
	if err := confluence.CheckResponse(http.MethodGet, spaceSettingsPath(spaceKey), resp.StatusCode(), resp.Body); err != nil {
		return SpaceSettings{}, fmt.Errorf("%s: %w", operation, err)
	}
	if resp.JSON200 == nil {
		return SpaceSettings{}, fmt.Errorf("%s: API returned an invalid success response", operation)
	}
	return spaceSettingsFromGenerated(*resp.JSON200)
}

// UpdateSpaceSettings sends v1 updateSpaceSettings. A PUT of the same values
// is idempotent, so the request keeps the transport's normal retry policy,
// like UpdateSpace; the caller confirms the result with a read.
func (s *Service) UpdateSpaceSettings(ctx context.Context, spaceKey string, req UpdateSpaceSettingsRequest) error {
	const operation = "update space settings"
	if strings.TrimSpace(spaceKey) == "" {
		return fmt.Errorf("%s: %w: space key is empty", operation, ErrRequestNotSent)
	}
	v1, err := s.client.V1(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w: %w", operation, ErrRequestNotSent, err)
	}
	body := v1gen.SpaceSettingsUpdate{RouteOverrideEnabled: req.RouteOverrideEnabled}
	if req.ContentMode != nil {
		body.ContentMode = nullable.NewNullableWithValue(v1gen.SpaceSettingsUpdateContentMode(*req.ContentMode))
	}
	resp, err := v1.UpdateSpaceSettingsWithResponse(ctx, spaceKey, body)
	if err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	if err := confluence.CheckResponse(http.MethodPut, spaceSettingsPath(spaceKey), resp.StatusCode(), resp.Body); err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return nil
}

func spaceSettingsFromGenerated(body v1gen.SpaceSettings) (SpaceSettings, error) {
	settings := SpaceSettings{RouteOverrideEnabled: body.RouteOverrideEnabled}
	if body.ContentMode.IsSpecified() && !body.ContentMode.IsNull() {
		mode, err := body.ContentMode.Get()
		if err != nil {
			return SpaceSettings{}, fmt.Errorf("get space settings: read contentMode: %w", err)
		}
		value := string(mode)
		settings.ContentMode = &value
	}
	if body.Editor != nil {
		settings.Editor = &SpaceEditorSettings{Page: body.Editor.Page, Blogpost: body.Editor.Blogpost, Default: body.Editor.Default}
	}
	return settings, nil
}
