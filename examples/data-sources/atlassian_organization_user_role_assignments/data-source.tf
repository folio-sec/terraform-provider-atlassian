data "atlassian_organization_user_role_assignments" "example" {
  organization_id = "your-organization-id"
  directory_id    = "your-directory-id"
  account_id      = "your-account-id"
  resource_ids    = ["ari:cloud:confluence::site/your-site-id"]
}
