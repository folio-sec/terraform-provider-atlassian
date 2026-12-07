resource "atlassian_confluence_site_permission_group" "example" {
  group_id = "00000000-0000-0000-0000-000000000000"

  operations = [
    {
      operation   = "use"
      target_type = "personalSpace"
    },
    {
      operation   = "create"
      target_type = "space"
    },
  ]
}
