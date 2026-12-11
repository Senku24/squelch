# --- Postgres 18 + TimescaleDB ---------------------------------------------------------------
# RDS and Aurora do not offer the TimescaleDB extension, so the database is a Timescale Cloud
# service in the same AWS region, reached over VPC peering. See docs/DECISIONS.md (WP15).
resource "timescale_service" "db" {
  name        = "${var.app_name}-${var.environment}"
  milli_cpu   = var.timescale_milli_cpu
  memory_gb   = var.timescale_memory_gb
  region_code = var.region
  ha_replicas = var.timescale_ha_replicas
}

# --- Redis 8 (leases, rate limits, WS fan-out) ---------------------------------------------
resource "aws_elasticache_subnet_group" "redis" {
  name       = "${var.app_name}-${var.environment}-redis"
  subnet_ids = module.vpc.private_subnets
}

resource "aws_security_group" "redis" {
  name   = "${var.app_name}-${var.environment}-redis"
  vpc_id = module.vpc.vpc_id
  ingress {
    from_port       = 6379
    to_port         = 6379
    protocol        = "tcp"
    security_groups = [module.eks.node_security_group_id]
  }
}

resource "random_password" "redis_auth" {
  length  = 48
  special = false
}

resource "aws_elasticache_replication_group" "redis" {
  replication_group_id       = "${var.app_name}-${var.environment}"
  description                = "Squelch leases, rate limits, idempotency keys"
  engine                     = "valkey"
  node_type                  = var.redis_node_type
  num_cache_clusters         = 2
  automatic_failover_enabled = true
  multi_az_enabled           = true
  subnet_group_name          = aws_elasticache_subnet_group.redis.name
  security_group_ids         = [aws_security_group.redis.id]
  transit_encryption_enabled = true
  at_rest_encryption_enabled = true
  auth_token                 = random_password.redis_auth.result
}

# --- Kafka API (Redpanda locally; MSK or Redpanda Cloud in the cloud) ----------------------
resource "aws_security_group" "kafka" {
  name   = "${var.app_name}-${var.environment}-kafka"
  vpc_id = module.vpc.vpc_id
  ingress {
    from_port       = 9092
    to_port         = 9098
    protocol        = "tcp"
    security_groups = [module.eks.node_security_group_id]
  }
}

resource "aws_msk_cluster" "events" {
  cluster_name           = "${var.app_name}-${var.environment}"
  kafka_version          = var.kafka_version
  number_of_broker_nodes = var.kafka_broker_count

  broker_node_group_info {
    instance_type   = var.kafka_instance_type
    client_subnets  = module.vpc.private_subnets
    security_groups = [aws_security_group.kafka.id]
    storage_info {
      ebs_storage_info { volume_size = 500 }
    }
  }

  encryption_info {
    encryption_in_transit {
      client_broker = "TLS"
      in_cluster    = true
    }
  }

  client_authentication {
    sasl { iam = true } # workload identity per service (BACKEND §5 topic ACLs)
  }
}

# --- Secrets (values set out of band; Terraform only creates the containers) ----------------
locals {
  app_secrets = [
    "JWT_SIGNING_KEY", "URL_SIGNING_KEY_CURRENT", "URL_SIGNING_KEY_PREVIOUS", "INTERNAL_TOKEN",
    "REVENUECAT_WEBHOOK_SECRET", "REVENUECAT_API_KEY", "ADSBLOL_API_KEY",
    "APNS_KEY_ID", "APNS_TEAM_ID", "APNS_KEY", "FCM_SERVICE_ACCOUNT",
    "LLM_API_KEY", "EDGE_CA_CERT", "EDGE_CA_KEY", "INGEST_UPLOAD_SECRET",
  ]
}

resource "aws_secretsmanager_secret" "app" {
  for_each = toset(local.app_secrets)
  name     = "${var.app_name}/${var.environment}/${each.value}"
}

resource "aws_secretsmanager_secret" "redis_auth" {
  name = "${var.app_name}/${var.environment}/REDIS_AUTH"
}

resource "aws_secretsmanager_secret_version" "redis_auth" {
  secret_id     = aws_secretsmanager_secret.redis_auth.id
  secret_string = random_password.redis_auth.result
}
