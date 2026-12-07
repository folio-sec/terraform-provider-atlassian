package space

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence"
	v2gen "github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence/v2/generated"
)

// SpaceProperty is the Terraform-facing model of v2 SpaceProperty. Value is
// the property value re-encoded as JSON, because the API accepts any JSON
// value there.
type SpaceProperty struct {
	ID            string
	Key           string
	Value         string
	VersionNumber int64
}

func spacePropertiesPath(spaceID string) string {
	return "/spaces/" + url.PathEscape(spaceID) + "/properties"
}

func spacePropertyPath(spaceID, propertyID string) string {
	return spacePropertiesPath(spaceID) + "/" + url.PathEscape(propertyID)
}

// GetSpaceProperties follows every page of getSpaceProperties. A non-nil key
// is the API's key filter.
func (s *Service) GetSpaceProperties(ctx context.Context, spaceID string, key *string) ([]SpaceProperty, error) {
	const operation = "get space properties"
	v2, err := s.client.V2(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	limit := int32(pageLimit)
	params := &v2gen.GetSpacePropertiesParams{Key: key, Limit: &limit}
	return collectGeneratedPages(operation, spacePropertiesPath(spaceID), func(cursor *string) (generatedPage[rawSpaceProperty], error) {
		params.Cursor = cursor
		resp, err := v2.GetSpacePropertiesWithResponse(ctx, spaceID, params)
		if err != nil {
			return generatedPage[rawSpaceProperty]{}, fmt.Errorf("request space property page: %w", err)
		}
		page := generatedPage[rawSpaceProperty]{statusCode: resp.StatusCode(), body: resp.Body}
		if resp.JSON200 != nil {
			var raw struct {
				Results *[]rawSpaceProperty `json:"results"`
			}
			if err := json.Unmarshal(resp.Body, &raw); err != nil {
				return generatedPage[rawSpaceProperty]{}, fmt.Errorf("decode space property page: %w", err)
			}
			page.results = raw.Results
			page.links = resp.JSON200.UnderscoreLinks
		}
		return page, nil
	}, spacePropertyFromRaw)
}

// GetSpacePropertyByID reads one space property.
func (s *Service) GetSpacePropertyByID(ctx context.Context, spaceID, propertyID string) (SpaceProperty, error) {
	const operation = "get space property by id"
	v2, err := s.client.V2(ctx)
	if err != nil {
		return SpaceProperty{}, fmt.Errorf("%s: %w", operation, err)
	}
	resp, err := v2.GetSpacePropertyByIdWithResponse(ctx, spaceID, propertyID)
	if err != nil {
		return SpaceProperty{}, fmt.Errorf("%s: %w", operation, err)
	}
	if err := confluence.CheckResponse(http.MethodGet, spacePropertyPath(spaceID, propertyID), resp.StatusCode(), resp.Body); err != nil {
		return SpaceProperty{}, fmt.Errorf("%s: %w", operation, err)
	}
	property, err := spacePropertyFromBody(resp.Body)
	if err != nil {
		return SpaceProperty{}, fmt.Errorf("%s: %w", operation, err)
	}
	return property, nil
}

// CreateSpaceProperty creates a property. The operation is not idempotent,
// so it is sent once; when the response cannot be read, the returned property
// still carries the id if Confluence returned one.
func (s *Service) CreateSpaceProperty(ctx context.Context, spaceID, key, value string) (SpaceProperty, error) {
	const operation = "create space property"
	raw, err := checkPropertyValue(value)
	if err != nil {
		return SpaceProperty{}, fmt.Errorf("%s: %w: %w", operation, ErrRequestNotSent, err)
	}
	v2, err := s.client.V2(ctx)
	if err != nil {
		return SpaceProperty{}, fmt.Errorf("%s: %w: %w", operation, ErrRequestNotSent, err)
	}
	body := v2gen.CreateSpacePropertyJSONRequestBody{Key: &key, Value: raw}
	resp, err := v2.CreateSpacePropertyWithResponse(confluence.WithoutRetry(ctx), spaceID, body)
	if err != nil {
		if resp == nil && errors.Is(err, confluence.ErrAuthorize) {
			return SpaceProperty{}, fmt.Errorf("%s: %w: %w", operation, ErrRequestNotSent, err)
		}
		return SpaceProperty{}, fmt.Errorf("%s: %w", operation, err)
	}
	if err := confluence.CheckResponse(http.MethodPost, spacePropertiesPath(spaceID), resp.StatusCode(), resp.Body); err != nil {
		return SpaceProperty{}, fmt.Errorf("%s: %w", operation, err)
	}
	// Any 2xx means the property exists, so a body that cannot be read is
	// reported as such rather than as an outcome that may not have applied.
	property, err := spacePropertyFromBody(resp.Body)
	if err != nil {
		var partial struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(resp.Body, &partial)
		return SpaceProperty{ID: partial.ID}, fmt.Errorf("%s: %w: %w", operation, ErrCreatedUnreadable, err)
	}
	return property, nil
}

// UpdateSpacePropertyByID writes a new version of a property. The API
// requires the next version number, so a resend of a request that was
// already applied would be rejected rather than applied twice; it is still
// sent once, and the caller confirms the outcome with a read.
func (s *Service) UpdateSpacePropertyByID(ctx context.Context, spaceID, propertyID, key, value string, versionNumber int64) error {
	const operation = "update space property by id"
	raw, err := checkPropertyValue(value)
	if err != nil {
		return fmt.Errorf("%s: %w: %w", operation, ErrRequestNotSent, err)
	}
	if versionNumber < 1 || versionNumber > int64(^uint32(0)>>1) {
		return fmt.Errorf("%s: %w: version number %d is out of range", operation, ErrRequestNotSent, versionNumber)
	}
	v2, err := s.client.V2(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w: %w", operation, ErrRequestNotSent, err)
	}
	number := int32(versionNumber)
	body := v2gen.UpdateSpacePropertyByIdJSONRequestBody{Key: &key, Value: raw}
	body.Version = &struct {
		Message *string `json:"message,omitempty"`
		Number  *int32  `json:"number,omitempty"`
	}{Number: &number}
	resp, err := v2.UpdateSpacePropertyByIdWithResponse(confluence.WithoutRetry(ctx), spaceID, propertyID, body)
	if err != nil {
		if resp == nil && errors.Is(err, confluence.ErrAuthorize) {
			return fmt.Errorf("%s: %w: %w", operation, ErrRequestNotSent, err)
		}
		return fmt.Errorf("%s: %w", operation, err)
	}
	if err := confluence.CheckResponse(http.MethodPut, spacePropertyPath(spaceID, propertyID), resp.StatusCode(), resp.Body); err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return nil
}

// DeleteSpacePropertyByID deletes a property.
func (s *Service) DeleteSpacePropertyByID(ctx context.Context, spaceID, propertyID string) error {
	const operation = "delete space property by id"
	v2, err := s.client.V2(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w: %w", operation, ErrRequestNotSent, err)
	}
	resp, err := v2.DeleteSpacePropertyByIdWithResponse(confluence.WithoutRetry(ctx), spaceID, propertyID)
	if err != nil {
		if resp == nil && errors.Is(err, confluence.ErrAuthorize) {
			return fmt.Errorf("%s: %w: %w", operation, ErrRequestNotSent, err)
		}
		return fmt.Errorf("%s: %w", operation, err)
	}
	if err := confluence.CheckResponse(http.MethodDelete, spacePropertyPath(spaceID, propertyID), resp.StatusCode(), resp.Body); err != nil {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return nil
}

// ErrCreatedUnreadable marks a create that Confluence acknowledged with a
// 2xx response whose body could not be read. The object exists, so the
// outcome is not ambiguous.
var ErrCreatedUnreadable = errors.New("created, but the response could not be read")

// checkPropertyValue rejects a value that is not JSON before anything is
// sent. The value itself is sent as json.RawMessage, so its numbers reach the
// API unchanged instead of passing through float64.
func checkPropertyValue(value string) (json.RawMessage, error) {
	if !json.Valid([]byte(value)) {
		return nil, fmt.Errorf("value is not valid JSON")
	}
	return json.RawMessage(value), nil
}

// rawSpaceProperty decodes a SpaceProperty with its value kept as raw JSON.
// The generated model decodes value into interface{}, which turns every
// number into float64 and would change large integers on the way back.
type rawSpaceProperty struct {
	ID      *string         `json:"id"`
	Key     *string         `json:"key"`
	Value   json.RawMessage `json:"value"`
	Version *struct {
		Number *int32 `json:"number"`
	} `json:"version"`
}

func spacePropertyFromBody(body []byte) (SpaceProperty, error) {
	var raw rawSpaceProperty
	if err := json.Unmarshal(body, &raw); err != nil {
		return SpaceProperty{}, fmt.Errorf("decode space property: %w", err)
	}
	return spacePropertyFromRaw(raw)
}

func spacePropertyFromRaw(row rawSpaceProperty) (SpaceProperty, error) {
	if row.ID == nil || row.Key == nil || row.Version == nil || row.Version.Number == nil {
		return SpaceProperty{}, fmt.Errorf("space property omitted a required field")
	}
	value := string(row.Value)
	if value == "" {
		value = "null"
	}
	return SpaceProperty{ID: *row.ID, Key: *row.Key, Value: value, VersionNumber: int64(*row.Version.Number)}, nil
}
