resource "atlassian_confluence_space_role_assignments" "example" {
  space_id = "123456"

  assignments = [
    {
      principal = {
        principal_type = "USER"
        principal_id   = "5b10ac8d82e05b22cc7d4ef5"
      }
      role_id = "11111111-1111-1111-1111-111111111111"
    },
    {
      # Keep the path a product-admin service account uses to reach the space.
      principal = {
        principal_type = "ACCESS_CLASS"
        principal_id   = "all-product-admins"
      }
      role_id = "22222222-2222-2222-2222-222222222222"
    },
  ]
}
