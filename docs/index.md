---
page_title: "Provider: Atlassian"
description: |-
  The Atlassian provider manages Atlassian Cloud resources.
---

# Atlassian Provider

Use the Atlassian provider to manage Atlassian Cloud resources. The provider
covers more than one Atlassian API family, and each family has its own
credential. Configure only the families you use; a type whose family is not
configured reports exactly which attribute to set.

## Cloud Admin APIs

Organization and Admin Control types authenticate with an Atlassian
organization API key. Supply it as `admin_api_key` or, preferably, through the
`ATLASSIAN_ADMIN_API_KEY` environment variable.

## Confluence Cloud

Confluence types authenticate against a site in one of three ways: as a service
account with OAuth 2.0 client credentials, as a service account with an API
token issued to it, or as an Atlassian account over HTTP basic auth. Configure
exactly one.

**Service account with client credentials (recommended for automation).** An
OAuth 2.0 credential created for a service account in the admin console.
Requests go through the `api.atlassian.com` gateway, so the site is identified
by its cloud id, which the provider discovers from `site_url` when `cloud_id`
is omitted.

```hcl
provider "atlassian" {
  site_url = "https://example.atlassian.net"

  service_account = {
    client_id     = var.client_id      # or ATLASSIAN_SERVICE_ACCOUNT_CLIENT_ID
    client_secret = var.client_secret  # or ATLASSIAN_SERVICE_ACCOUNT_CLIENT_SECRET
  }
}
```

The credential's scopes bound what the provider can do, and **a credential
holds at most 50**. Each data source and resource page lists the scopes that
type needs; grant the union of the ones your configuration uses. A scope is
checked when an operation runs, so a type you only read from costs only its
read scope.

When one credential cannot hold every scope you need, configure several
provider aliases, each with its own credential, and issue all of them from the
**same service account**: the account that creates or updates a space is
recorded on it, so credentials from different accounts would leave objects
attributed to more than one identity.

```hcl
provider "atlassian" {
  alias    = "spaces_readonly"
  site_url = "https://example.atlassian.net"
  service_account = {
    client_id     = var.readonly_client_id
    client_secret = var.readonly_client_secret
  }
}

provider "atlassian" {
  alias    = "spaces_admin"
  site_url = "https://example.atlassian.net"
  service_account = {
    client_id     = var.admin_client_id
    client_secret = var.admin_client_secret
  }
}

data "atlassian_confluence_spaces" "all" {
  provider = atlassian.spaces_readonly
}

resource "atlassian_confluence_space" "docs" {
  provider = atlassian.spaces_admin
  key      = "DOCS"
  name     = "Documentation"
}
```

**Service account with an API token.** An API token issued to the same kind of
service account, sent as a bearer token. It also goes through the
`api.atlassian.com` gateway and identifies the site the same way, but there is
no token exchange: the token is used as configured.

```hcl
provider "atlassian" {
  site_url = "https://example.atlassian.net"

  service_account = {
    api_token = var.service_account_api_token # or ATLASSIAN_SERVICE_ACCOUNT_API_TOKEN
  }
}
```

Its scopes are chosen when the token is created and **cannot be changed
afterwards**, so issue it with every scope the configuration needs. One detail
does not apply to client credentials: the Confluence operations this provider
runs against the v1 REST API are reachable by an API token only when it also
carries the classic scope names, so a token that manages a space through its
whole lifecycle needs `write:confluence-space` and
`read:confluence-space.summary` alongside the granular ones each resource page
lists. Every `service_account` attribute falls back to a variable under one prefix:
`ATLASSIAN_SERVICE_ACCOUNT_CLIENT_ID`,
`ATLASSIAN_SERVICE_ACCOUNT_CLIENT_SECRET`,
`ATLASSIAN_SERVICE_ACCOUNT_API_TOKEN` and
`ATLASSIAN_SERVICE_ACCOUNT_CLOUD_ID`. `ATLASSIAN_API_TOKEN` is basic auth's
variable and does not configure this credential.

**Atlassian account with an API token.** HTTP basic auth as a user, with an API
token created at https://id.atlassian.com/manage/api-tokens. Authorization
follows that user's own permissions.

```hcl
provider "atlassian" {
  site_url = "https://example.atlassian.net"

  basic_auth = {
    email     = var.email      # or ATLASSIAN_EMAIL
    api_token = var.api_token  # or ATLASSIAN_API_TOKEN
  }
}
```

The Confluence types built on the Atlassian GraphQL gateway
(`atlassian_confluence_default_space_role_assignment`,
`atlassian_confluence_site_permission_group`,
`atlassian_confluence_system_operation_role_configuration` and their data
sources) work **only** with this credential. Their fields require the
`confluence:atlassian-external` scope, which neither a scoped API token nor a
service account can be granted, so those configurations return an error for
these types before sending a request.

**Atlassian account with a scoped API token.** Atlassian accepts scoped API
tokens only through the `api.atlassian.com` gateway, not on the site itself.
Set `scoped_api_token = true` to send the same basic auth credential there. The
site's cloud ID is always discovered from `site_url`; `service_account.cloud_id`
does not apply. Authorization still follows the user's own permissions, and
the token must also carry the scopes each data source and resource page lists.
This is the way to manage types that Confluence does not let service accounts
manage, such as `atlassian_confluence_space_role`, without an unscoped token.

Like a service account API token, a scoped token's scopes are fixed when it is
created. The full lifecycle of `atlassian_confluence_space_role` has been
verified with a token issued with the scopes its page lists. Whether a scoped user token also
needs the classic scope names for the operations this provider runs against
the v1 REST API, as a service account API token does, has **not been
verified**. If a space create, update or delete is refused with 401 or 403,
issue a token that also carries `write:confluence-space` and
`read:confluence-space.summary`.

```hcl
provider "atlassian" {
  site_url = "https://example.atlassian.net"

  basic_auth = {
    email            = var.email
    api_token        = var.scoped_api_token
    scoped_api_token = true
  }
}
```

Every credential attribute falls back to an environment variable, so a block
may be omitted entirely when its variables are set. `scoped_api_token` is not a
credential and has no variable: write `basic_auth = { scoped_api_token = true }`
even when the email and token come from the environment. Because the variable
names are shared with other Atlassian tooling, a configuration error about
conflicting credentials states where each value came from.

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `admin_api_key` (String, Sensitive) Atlassian organization API key used for Cloud Admin APIs. May also be set with ATLASSIAN_ADMIN_API_KEY. Leave unset when only Confluence types are used.
- `basic_auth` (Attributes) Authenticate to Confluence as an Atlassian account using HTTP basic auth with an API token. Requests are sent to site_url, or through the api.atlassian.com gateway when scoped_api_token is true. Exactly one of basic_auth and service_account may be configured. (see [below for nested schema](#nestedatt--basic_auth))
- `service_account` (Attributes) Authenticate to Confluence as a service account, either with OAuth 2.0 client credentials or with an API token issued to the service account. Requests are sent through the api.atlassian.com gateway, so the site is identified by cloud_id. Configure exactly one of the two credentials, and exactly one of basic_auth and service_account. (see [below for nested schema](#nestedatt--service_account))
- `site_url` (String) Confluence Cloud site URL, for example https://example.atlassian.net. A bare host is accepted. Must not carry a path, query, or fragment. Required with basic_auth; with service_account it is only needed when cloud_id is omitted, to discover it. May also be set with ATLASSIAN_SITE_URL.

<a id="nestedatt--basic_auth"></a>
### Nested Schema for `basic_auth`

Optional:

- `api_token` (String, Sensitive) API token created for the account at id.atlassian.com. May also be set with ATLASSIAN_API_TOKEN.
- `email` (String) Email of the Atlassian account. May also be set with ATLASSIAN_EMAIL.
- `scoped_api_token` (Boolean) Set to true when api_token is a scoped API token. Atlassian accepts scoped API tokens only through the api.atlassian.com gateway, so requests are sent there instead of to site_url, and the site's cloud ID is discovered from site_url. The token must carry the OAuth scopes listed for each data source and resource. service_account.cloud_id does not apply: the cloud ID is always discovered. There is no environment variable for this attribute, so write basic_auth = { scoped_api_token = true } even when email and api_token come from the environment. Defaults to false.


<a id="nestedatt--service_account"></a>
### Nested Schema for `service_account`

Optional:

- `api_token` (String, Sensitive) API token issued to the service account, sent as a bearer token. Set this instead of client_id and client_secret. Its scopes are fixed when it is created and cannot be changed afterwards, so it must be issued with every scope the configuration needs. May also be set with ATLASSIAN_SERVICE_ACCOUNT_API_TOKEN.
- `client_id` (String) OAuth 2.0 client ID of the service account credential. May also be set with ATLASSIAN_SERVICE_ACCOUNT_CLIENT_ID.
- `client_secret` (String, Sensitive) OAuth 2.0 client secret of the service account credential. May also be set with ATLASSIAN_SERVICE_ACCOUNT_CLIENT_SECRET.
- `cloud_id` (String) Cloud ID of the Confluence site, a lowercase UUID. When omitted it is discovered from site_url on first use. May also be set with ATLASSIAN_SERVICE_ACCOUNT_CLOUD_ID.
