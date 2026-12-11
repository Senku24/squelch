variable "app_name" {
  description = "Brand placeholder (APP_NAME); used as a resource prefix."
  type        = string
  default     = "squelch"
}

variable "environment" {
  description = "staging or production."
  type        = string
  validation {
    condition     = contains(["staging", "production"], var.environment)
    error_message = "environment must be staging or production."
  }
}

variable "region" {
  description = "The single cloud region (BACKEND §1: single region + CDN)."
  type        = string
  default     = "us-east-1"
}

variable "vpc_cidr" {
  type    = string
  default = "10.40.0.0/16"
}

variable "availability_zones" {
  type    = list(string)
  default = ["us-east-1a", "us-east-1b", "us-east-1c"]
}

# --- Kubernetes -----------------------------------------------------------------------------
variable "kubernetes_version" {
  type    = string
  default = "1.34"
}

variable "general_node_instance_types" {
  description = "API/WS, ingest, relay, fusion, notifier."
  type        = list(string)
  default     = ["m7g.xlarge"]
}

variable "general_node_count" {
  type = object({ min = number, max = number, desired = number })
  default = { min = 3, max = 30, desired = 4 }
}

variable "gpu_node_instance_types" {
  description = "faster-whisper ASR workers."
  type        = list(string)
  default     = ["g6.xlarge"]
}

variable "gpu_node_count" {
  type = object({ min = number, max = number, desired = number })
  default = { min = 1, max = 12, desired = 2 }
}

variable "admin_cidrs" {
  description = "CIDRs allowed to reach the Kubernetes API (office/VPN)."
  type        = list(string)
  default     = []
}

# --- Data -----------------------------------------------------------------------------------
variable "timescale_milli_cpu" {
  description = "Timescale Cloud service size (Postgres 18 + TimescaleDB, managed HA)."
  type        = number
  default     = 2000
}

variable "timescale_memory_gb" {
  type    = number
  default = 8
}

variable "timescale_ha_replicas" {
  type    = number
  default = 1
}

variable "redis_node_type" {
  type    = string
  default = "cache.m7g.large"
}

variable "kafka_instance_type" {
  description = "MSK broker type. Any Kafka-API cluster works (Redpanda Cloud is a drop-in)."
  type        = string
  default     = "kafka.m7g.large"
}

variable "kafka_broker_count" {
  type    = number
  default = 3
}

variable "kafka_version" {
  type    = string
  default = "3.9.x"
}

# --- Storage and CDN ------------------------------------------------------------------------
variable "audio_retention_days" {
  description = "MARKETS_AND_LEGAL rule 7: audio kept 30 days."
  type        = number
  default     = 30
}

variable "cdn_domain" {
  description = "Public hostname of the LL-HLS CDN, e.g. live.squelch.example. Empty: default CloudFront domain."
  type        = string
  default     = ""
}

variable "cdn_certificate_arn" {
  description = "ACM certificate (us-east-1) for cdn_domain."
  type        = string
  default     = ""
}

variable "relay_origin_domain" {
  description = "DNS name of the relay origin load balancer (created by the k8s ingress controller)."
  type        = string
}

variable "cdn_price_class" {
  description = "PriceClass_All covers India; PriceClass_200 excludes some regions."
  type        = string
  default     = "PriceClass_All"
}
