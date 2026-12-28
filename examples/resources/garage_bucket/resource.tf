resource "garage_bucket" "website" {
  global_alias   = "my-website"
  website_access = true
  index_document = "index.html"
  error_document = "error.html"
  max_size       = 5368709120 # 5 GiB
  max_objects    = 100000
}

# Use the global alias when making cross-origin S3 requests.
# CORS management requires Garage 2.6.0 or a compatible later 2.x release
# and a token that can read GetClusterStatus.
resource "garage_bucket" "browser_assets" {
  global_alias = "my-browser-assets"
  cors_rules = [
    {
      allowed_origins = ["https://app.example.com"]
      allowed_methods = ["GET", "HEAD"]
      expose_headers  = ["ETag"]
    }
  ]
}

# Use dedicated prefixes so lifecycle rules apply only to the intended data.
resource "garage_bucket" "temporary_uploads" {
  global_alias = "my-temporary-uploads"
  lifecycle_rules = [
    {
      id      = "expire-intermediate-results"
      enabled = true
      filter  = { prefix = "processing/tmp/" }
      expiration = {
        days = 30
      }
    },
    {
      id      = "abort-unfinished-ingest"
      enabled = true
      filter  = { prefix = "ingest/" }
      abort_incomplete_multipart_upload = {
        days_after_initiation = 7
      }
    }
  ]
}
