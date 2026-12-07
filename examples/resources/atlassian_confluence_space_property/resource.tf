resource "atlassian_confluence_space_property" "example" {
  space_id = "229378"
  key      = "team-metadata"
  value = jsonencode({
    owner = "platform"
  })
}
