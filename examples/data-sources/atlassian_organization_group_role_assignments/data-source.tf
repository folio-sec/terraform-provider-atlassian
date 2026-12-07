data "atlassian_organization_group_role_assignments" "example" {
  organization_id = "your-organization-id"
  directory_id    = "your-directory-id"
  group_id        = "your-group-id"
}
