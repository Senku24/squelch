terraform {
  required_version = ">= 1.9"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
    timescale = {
      source  = "timescale/timescale"
      version = "~> 2.0"
    }
    random = {
      source  = "hashicorp/random"
      version = "~> 3.6"
    }
  }

  # State lives in a bucket created out of band (bootstrap); fill in per environment with
  # `terraform init -backend-config=env/<env>.backend.hcl`.
  backend "s3" {}
}

provider "aws" {
  region = var.region
  default_tags {
    tags = {
      app         = var.app_name
      environment = var.environment
      managed_by  = "terraform"
    }
  }
}

# CloudFront certificates must live in us-east-1.
provider "aws" {
  alias  = "us_east_1"
  region = "us-east-1"
}

# Credentials come from TIMESCALE_ACCESS_KEY / TIMESCALE_SECRET_KEY / TIMESCALE_PROJECT_ID in the
# environment (CI secret store), never from this repo.
provider "timescale" {}
