// Package graphql sends Confluence administration requests to the Atlassian
// GraphQL gateway. It covers settings that have no operation in the public
// Confluence REST API: site permissions, system operation roles, and the
// default space role assignments.
//
// Requests are written by hand instead of generated. Atlassian publishes no
// schema file for these fields and does not document them; the schema is
// available only by introspection with a credential. A generator would
// therefore run on a schema subset assembled by hand, which is no more
// trustworthy than the typed structs in the service layer and could not be
// refreshed in CI. Authentication, retries and HTTP error classification come
// from the shared Confluence transport.
package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/folio-sec/terraform-provider-atlassian/internal/client/confluence"
)

// maxResponseBytes bounds a response body. The largest response this package
// reads is one page of site permission groups.
const maxResponseBytes = 8 << 20

// Client sends GraphQL operations through a configured Confluence transport.
type Client struct {
	base *confluence.Client
}

// New wraps a configured Confluence transport.
func New(base *confluence.Client) *Client {
	return &Client{base: base}
}

// CloudID returns the cloud id of the configured site, which fields scoped to
// a site take as an argument.
func (c *Client) CloudID(ctx context.Context) (string, error) {
	if err := c.checkSupported(); err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	cloudID, err := c.base.SiteCloudID(ctx)
	if err != nil {
		return "", fmt.Errorf("%w: resolve cloud id: %w", ErrNotSent, err)
	}
	return cloudID, nil
}

// ErrUnsupportedAuth reports a provider configuration these fields cannot
// work with. Every field requires the confluence:atlassian-external scope,
// which only an unscoped API token carries: a service account token was
// refused for lacking it, and the scoped API token creation screen does not
// offer it. Measured on 2026-12-07 and 2026-12-08.
var ErrUnsupportedAuth = errors.New("the Confluence GraphQL types require basic_auth with an unscoped API token; " +
	"service_account and basic_auth.scoped_api_token cannot be granted the confluence:atlassian-external scope these fields require")

// checkSupported refuses the modes that authenticate only at
// api.atlassian.com: they cannot carry the scope these fields need, and fields
// without a cloudId argument cannot be routed there at all. CloudID and
// endpoint both call it, so nothing, not even cloud id discovery, is sent
// under those modes.
func (c *Client) checkSupported() error {
	if c.base.UsesGateway() {
		return ErrUnsupportedAuth
	}
	return nil
}

// endpoint is the site's gateway path, where an unscoped API token
// authenticates.
func (c *Client) endpoint() (string, error) {
	if err := c.checkSupported(); err != nil {
		return "", err
	}
	site := c.base.SiteURL()
	if site == nil {
		return "", fmt.Errorf("site_url is not configured")
	}
	return site.JoinPath("/gateway/api/graphql").String(), nil
}

// ErrNotSent marks a failure before the request left this client, such as a
// missing site URL or an unresolvable cloud id. Nothing reached the server.
var ErrNotSent = errors.New("request not sent")

// ResponseError reports the errors a GraphQL response listed at its top
// level. Only rejected input -- an unsupported operation pair -- was observed
// to arrive this way, and it was not applied. The gateway federates several
// services and may report a downstream failure the same way, so whether a
// mutation ran is not settled by this error.
type ResponseError struct {
	Operation string
	Messages  []string
}

func (e *ResponseError) Error() string {
	return "GraphQL response listed errors: " + strings.Join(e.Messages, "; ")
}

// MutationError reports a mutation payload with success false. The server
// reached the mutation and refused it.
type MutationError struct {
	Operation string
	Messages  []string
}

func (e *MutationError) Error() string {
	if len(e.Messages) == 0 {
		return "GraphQL mutation did not succeed"
	}
	return "GraphQL mutation did not succeed: " + strings.Join(e.Messages, "; ")
}

// OutcomeMayBeAmbiguous reports whether a failed mutation may still have been
// applied. A request that was never sent, a payload in which the mutation
// itself reported no success, and a 4xx are settled. Transport failures, 5xx,
// gateway routing failures and top-level GraphQL errors are not.
func OutcomeMayBeAmbiguous(err error) bool {
	var mutationErr *MutationError
	if errors.Is(err, ErrNotSent) || errors.Is(err, confluence.ErrAuthorize) || errors.As(err, &mutationErr) {
		return false
	}
	var httpErr *confluence.HTTPError
	if !errors.As(err, &httpErr) {
		return true
	}
	return httpErr.StatusCode >= http.StatusInternalServerError || httpErr.GatewayRouting
}

// Mutate sends a mutation once. The transport would retry a transport
// failure or 5xx and return only the last attempt, so a later 4xx could hide
// an earlier attempt that was applied; sent once, the error describes the only
// attempt and OutcomeMayBeAmbiguous can classify it. A 429 is still retried,
// as the server did not process it.
func (c *Client) Mutate(ctx context.Context, operation, query string, variables map[string]any, out any) error {
	return c.Do(confluence.WithoutRetry(ctx), operation, query, variables, out)
}

// Do sends one named operation and decodes its data into out. Errors are not
// prefixed with the operation; the caller adds the context it knows. The
// transport retries it on transport failures and 5xx, so use it for queries
// and Mutate for mutations.
func (c *Client) Do(ctx context.Context, operation, query string, variables map[string]any, out any) error {
	endpoint, err := c.endpoint()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	if variables == nil {
		variables = map[string]any{}
	}
	body, err := json.Marshal(map[string]any{"operationName": operation, "query": query, "variables": variables})
	if err != nil {
		return fmt.Errorf("%w: encode request: %w", ErrNotSent, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: create request: %w", ErrNotSent, err)
	}
	if err := c.base.EditRequest(ctx, req); err != nil {
		return fmt.Errorf("prepare request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.base.HTTPClient().Do(req)
	if err != nil {
		return fmt.Errorf("send request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if err := confluence.CheckResponse(http.MethodPost, endpoint, resp.StatusCode, raw); err != nil {
		return fmt.Errorf("check response: %w", err)
	}
	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if len(envelope.Errors) > 0 {
		messages := make([]string, 0, len(envelope.Errors))
		for _, e := range envelope.Errors {
			messages = append(messages, e.Message)
		}
		return &ResponseError{Operation: operation, Messages: messages}
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return fmt.Errorf("response had no data")
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("decode data: %w", err)
	}
	return nil
}

// Payload is the result shape the mutations here share. Errors is null in some
// payloads and an empty list in others when the mutation succeeds.
type Payload struct {
	Success bool `json:"success"`
	Errors  []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// Check converts a payload that did not succeed into a MutationError.
func (p Payload) Check(operation string) error {
	if p.Success {
		return nil
	}
	messages := make([]string, 0, len(p.Errors))
	for _, e := range p.Errors {
		messages = append(messages, e.Message)
	}
	return &MutationError{Operation: operation, Messages: messages}
}
