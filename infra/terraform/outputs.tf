output "cluster_name" {
  value = module.eks.cluster_name
}

output "cdn_domain" {
  value = var.cdn_domain != "" ? var.cdn_domain : aws_cloudfront_distribution.live.domain_name
}

output "cdn_distribution_id" {
  value = aws_cloudfront_distribution.live.id
}

output "cdn_purge_hint" {
  description = "Kill switch step 3 (docs/runbooks/kill-switch.md)."
  value       = "aws cloudfront create-invalidation --distribution-id ${aws_cloudfront_distribution.live.id} --paths '/v1/live/<feed_id>/*'"
}

output "media_bucket" {
  value = aws_s3_bucket.media.bucket
}

output "redis_endpoint" {
  value = aws_elasticache_replication_group.redis.primary_endpoint_address
}

output "kafka_bootstrap_brokers_iam" {
  value = aws_msk_cluster.events.bootstrap_brokers_sasl_iam
}

output "database_host" {
  value = timescale_service.db.hostname
}

output "secret_names" {
  description = "Populate these in Secrets Manager; the cluster reads them via External Secrets."
  value       = [for s in aws_secretsmanager_secret.app : s.name]
}
