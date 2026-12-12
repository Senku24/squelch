# LL-HLS CDN in front of the relay origin (contracts/relay.md §4).
#
# Signed URLs: the token is part of the path (/v1/live/{feed}/{rendition}/{exp}.{sig}/...) and
# the relay validates it (HMAC, URL_SIGNING_KEY_CURRENT/PREVIOUS). The CDN caches by full path
# and query, so a rendition token can never fetch another rendition, and the kill switch works
# at the origin on every playlist refresh. CloudFront key groups are therefore not used.
#
# Request collapsing + origin shield keep the origin flat during a 100x spike (ACCEPTANCE C8).

resource "aws_cloudfront_cache_policy" "llhls" {
  name        = "${var.app_name}-${var.environment}-llhls"
  min_ttl     = 0
  default_ttl = 1
  max_ttl     = 86400 # init.mp4; parts/segments 120 s; playlists 1 s or no-cache (origin headers)

  parameters_in_cache_key_and_forwarded_to_origin {
    enable_accept_encoding_gzip   = true
    enable_accept_encoding_brotli = true
    headers_config { header_behavior = "none" }
    cookies_config { cookie_behavior = "none" }
    query_strings_config {
      query_string_behavior = "whitelist" # LL-HLS blocking reload parameters
      query_strings { items = ["_HLS_msn", "_HLS_part", "_HLS_skip"] }
    }
  }
}

resource "aws_cloudfront_response_headers_policy" "llhls" {
  name = "${var.app_name}-${var.environment}-llhls"
  cors_config {
    access_control_allow_credentials = false
    access_control_allow_headers { items = ["*"] }
    access_control_allow_methods { items = ["GET", "HEAD"] }
    access_control_allow_origins { items = ["*"] }
    origin_override = false
  }
}

resource "aws_cloudfront_distribution" "live" {
  enabled         = true
  comment         = "${var.app_name} ${var.environment} live audio (LL-HLS)"
  price_class     = var.cdn_price_class
  aliases         = var.cdn_domain == "" ? [] : [var.cdn_domain]
  is_ipv6_enabled = true
  http_version    = "http2and3"

  origin {
    origin_id   = "relay"
    domain_name = var.relay_origin_domain
    custom_origin_config {
      http_port              = 80
      https_port             = 443
      origin_protocol_policy = "https-only"
      origin_ssl_protocols   = ["TLSv1.2"]
      origin_read_timeout    = 10 # blocking reloads hold up to 3 x 2 s
    }
    origin_shield {
      enabled              = true
      origin_shield_region = var.region
    }
  }

  default_cache_behavior {
    target_origin_id           = "relay"
    viewer_protocol_policy     = "https-only"
    allowed_methods            = ["GET", "HEAD", "OPTIONS"]
    cached_methods             = ["GET", "HEAD"]
    compress                   = true
    cache_policy_id            = aws_cloudfront_cache_policy.llhls.id
    response_headers_policy_id = aws_cloudfront_response_headers_policy.llhls.id
  }

  restrictions {
    geo_restriction {
      # Markets: US, CA, UK, IN only. UK/IN users may stream US/CA feeds (rule 5).
      restriction_type = "whitelist"
      locations        = ["US", "CA", "GB", "IN"]
    }
  }

  viewer_certificate {
    cloudfront_default_certificate = var.cdn_certificate_arn == ""
    acm_certificate_arn            = var.cdn_certificate_arn == "" ? null : var.cdn_certificate_arn
    ssl_support_method             = var.cdn_certificate_arn == "" ? null : "sni-only"
    minimum_protocol_version       = var.cdn_certificate_arn == "" ? "TLSv1" : "TLSv1.2_2021"
  }

  logging_config {
    bucket          = aws_s3_bucket.cdn_logs.bucket_domain_name
    include_cookies = false
    prefix          = "live/"
  }
}

# CDN access logs feed cdn_egress_bytes_total and the load test's log replay (tools/loadtest).
resource "aws_s3_bucket" "cdn_logs" {
  bucket = "${var.app_name}-${var.environment}-cdn-logs"
}

resource "aws_s3_bucket_ownership_controls" "cdn_logs" {
  bucket = aws_s3_bucket.cdn_logs.id
  rule { object_ownership = "BucketOwnerPreferred" }
}

resource "aws_s3_bucket_lifecycle_configuration" "cdn_logs" {
  bucket = aws_s3_bucket.cdn_logs.id
  rule {
    id     = "expire"
    status = "Enabled"
    filter {}
    expiration { days = 30 }
  }
}
