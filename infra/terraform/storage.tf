# Audio, clips and lesson audio. Private; the API hands out signed URLs.
resource "aws_s3_bucket" "media" {
  bucket = "${var.app_name}-${var.environment}-media"
}

resource "aws_s3_bucket_public_access_block" "media" {
  bucket                  = aws_s3_bucket.media.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_server_side_encryption_configuration" "media" {
  bucket = aws_s3_bucket.media.id
  rule {
    apply_server_side_encryption_by_default { sse_algorithm = "aws:kms" }
  }
}

resource "aws_s3_bucket_versioning" "media" {
  bucket = aws_s3_bucket.media.id
  versioning_configuration { status = "Suspended" } # deletion must really delete (privacy)
}

# Retention (MARKETS_AND_LEGAL rule 7): raw audio 30 days. Clips are deleted by the app
# (account deletion, max age) and lessons are kept.
resource "aws_s3_bucket_lifecycle_configuration" "media" {
  bucket = aws_s3_bucket.media.id
  rule {
    id     = "audio-retention"
    status = "Enabled"
    filter { prefix = "audio/" }
    expiration { days = var.audio_retention_days }
  }
  rule {
    id     = "abort-multipart"
    status = "Enabled"
    filter {}
    abort_incomplete_multipart_upload { days_after_initiation = 1 }
  }
}
