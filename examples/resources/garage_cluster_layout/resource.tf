# Replace these example IDs with three connected Garage storage nodes.
resource "garage_cluster_layout" "cluster" {
  roles = {
    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" = {
      zone     = "zone-a"
      capacity = 1073741824
    }
    "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" = {
      zone     = "zone-b"
      capacity = 1073741824
    }
    "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc" = {
      zone     = "zone-c"
      capacity = 1073741824
    }
  }
}
