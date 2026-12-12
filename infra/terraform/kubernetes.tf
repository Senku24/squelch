# Managed Kubernetes for every cloud service (api, ingest, relay, fusion, asr, notifier,
# events, web-share). Workloads are deployed by the app pipeline, not by Terraform.
module "eks" {
  source  = "terraform-aws-modules/eks/aws"
  version = "~> 21.0"

  name               = "${var.app_name}-${var.environment}"
  kubernetes_version = var.kubernetes_version

  vpc_id     = module.vpc.vpc_id
  subnet_ids = module.vpc.private_subnets

  endpoint_public_access       = length(var.admin_cidrs) > 0
  endpoint_public_access_cidrs = var.admin_cidrs

  enable_irsa = true

  eks_managed_node_groups = {
    general = {
      instance_types = var.general_node_instance_types
      ami_type       = "AL2023_ARM_64_STANDARD"
      min_size       = var.general_node_count.min
      max_size       = var.general_node_count.max
      desired_size   = var.general_node_count.desired
      labels         = { workload = "general" }
    }
    gpu = {
      instance_types = var.gpu_node_instance_types
      ami_type       = "AL2023_x86_64_NVIDIA"
      min_size       = var.gpu_node_count.min
      max_size       = var.gpu_node_count.max
      desired_size   = var.gpu_node_count.desired
      labels         = { workload = "asr" }
      taints = {
        gpu = { key = "nvidia.com/gpu", value = "true", effect = "NO_SCHEDULE" }
      }
    }
  }
}
