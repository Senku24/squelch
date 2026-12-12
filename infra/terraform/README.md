# Terraform (skeleton)

One region, managed Kubernetes, Postgres 18 + TimescaleDB, Redis, a Kafka-API event log, an S3 bucket, and a CDN in front of the LL-HLS relay (`docs/BACKEND.md` §1 and §8). This is a **skeleton**: it takes variables only and holds no secrets. It has not been applied or `terraform validate`d in this repo (no Terraform binary on the build machine).

| File | Resources |
| --- | --- |
| `network.tf` | VPC across 3 AZs, private and public subnets, NAT |
| `kubernetes.tf` | EKS with a general node group (arm64) and a GPU node group (ASR, tainted) |
| `data.tf` | Timescale Cloud service (Postgres 18 + TimescaleDB, HA), ElastiCache (Valkey, Redis-compatible), MSK (Kafka API, IAM auth), Secrets Manager containers for every app secret |
| `storage.tf` | Private, encrypted media bucket; `audio/` expires after 30 days (retention rule) |
| `cdn.tf` | CloudFront with origin shield and request collapsing; cache key includes the LL-HLS query parameters; geo whitelist US, CA, GB, IN; access logs to S3 (for egress metrics and load-test replay) |
| `outputs.tf` | Endpoints, the CDN purge command for the kill switch, secret names |

```sh
cp terraform.tfvars.example staging.tfvars
cp env.backend.hcl.example env/staging.backend.hcl   # state bucket created once, out of band
terraform init -backend-config=env/staging.backend.hcl
terraform plan -var-file=staging.tfvars
```

Credentials: AWS through the CI role (OIDC). Timescale through `TIMESCALE_ACCESS_KEY`, `TIMESCALE_SECRET_KEY` and `TIMESCALE_PROJECT_ID`. Secret values are put into Secrets Manager by an operator, never by Terraform. The one exception is the Redis auth token: Terraform generates it, so it sits in state, which is why the state bucket is encrypted and access-restricted.

## Notes

- **Why Timescale Cloud:** RDS and Aurora don't ship the TimescaleDB extension that `db/schema.sql` needs. Peering between the Timescale VPC and ours isn't modelled yet.
- **Signed URLs:** the relay validates the HMAC token in the path, so the CDN only caches. Tokens differ per rendition and the cache key is the full path, so a `d60` grant can never be served real-time audio from cache.
- **Kafka:** MSK is the default. Redpanda Cloud (BYOC) is a drop-in through the Kafka API. Topic and partition counts come from `contracts/events.md`. Create them with the app's migration job, not with Terraform.
- **Not here (deployed by the app pipeline):** Kubernetes workloads, ingress controller, External Secrets, Prometheus/Grafana (`infra/observability`), and the receiver VPN.
