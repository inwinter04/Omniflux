# Kubernetes Helm Deployment

The official chart is stored at `deploy/helm/omniflux`. It deploys Omniflux as a Kubernetes Deployment and Service, with optional Ingress, PDB, HPA, and ServiceMonitor resources. The chart does not package PostgreSQL or Redis. Production must use external PostgreSQL, Redis, and an application Secret. Every replica must connect to the same PostgreSQL and Redis and use the same master-key configuration.

## Prerequisites

| Component | Requirement |
| :--- | :--- |
| Kubernetes | 1.25+; Prometheus Operator CRDs are required when ServiceMonitor is enabled |
| Helm | 3.x |
| Image | Pushed to a registry reachable by the cluster |
| PostgreSQL | 16+ with an existing database, account, and migrated schema |
| Redis | 7.0+, reachable by every replica |
| Secret | Database URL, Redis address, pepper, master key or external KMS settings |

On first start, Omniflux runs migrations and creates the initial administrator. Back up PostgreSQL before an image upgrade. Never point two releases with different master keys at the same database.

## Prepare the image

Build and push the image from the repository root:

```bash
docker build -t registry.example.com/omniflux/omniflux:v1.0.0 .
docker push registry.example.com/omniflux/omniflux:v1.0.0
```

Replace the registry, tag, and domain in the examples with your own values.

## Prepare the application Secret

Prefer an external secret-management workflow in production. Replace every placeholder before running:

```bash
kubectl create namespace omniflux

kubectl --namespace omniflux create secret generic omniflux-prod \
  --from-literal=OMNIFLUX_DATABASE_URL='postgres://USER:PASSWORD@POSTGRES_HOST:5432/omniflux?sslmode=require' \
  --from-literal=OMNIFLUX_REDIS_ADDR='REDIS_HOST:6379' \
  --from-literal=OMNIFLUX_MASTER_KEY='BASE64_32_BYTE_MASTER_KEY' \
  --from-literal=OMNIFLUX_API_KEY_PEPPER='RANDOM_PEPPER_MIN_32_CHARACTERS' \
  --from-literal=OMNIFLUX_BOOTSTRAP_PASSWORD='STRONG_BOOTSTRAP_PASSWORD'
```

An existing Secret does not need those key names. Map Omniflux environment variables to your key names in values. The example overrides five key names; other sensitive variables still use their default same-name keys, and missing Secret keys surface later as application configuration errors:

```yaml
secret:
  existingSecret: omniflux-prod
  keys:
    OMNIFLUX_DATABASE_URL: DATABASE_URL
    OMNIFLUX_REDIS_ADDR: REDIS_ADDR
    OMNIFLUX_MASTER_KEY: MASTER_KEY
    OMNIFLUX_API_KEY_PEPPER: API_KEY_PEPPER
    OMNIFLUX_BOOTSTRAP_PASSWORD: BOOTSTRAP_PASSWORD
```

The bootstrap email is non-sensitive and belongs in `config.OMNIFLUX_BOOTSTRAP_EMAIL`. Once the user table is not empty, bootstrap email and password are ignored.

## Install

Create `production-values.yaml`:

```yaml
replicaCount: 2

image:
  repository: registry.example.com/omniflux/omniflux
  tag: v1.0.0

imagePullSecrets:
  - name: registry-credentials

config:
  OMNIFLUX_ENV: production
  OMNIFLUX_HTTP_ADDR: 0.0.0.0:8080
  OMNIFLUX_BOOTSTRAP_EMAIL: admin@example.com
  OMNIFLUX_RATE_LIMIT_PER_MIN: "60"
  OMNIFLUX_SHUTDOWN_DRAIN_SECONDS: "30"
  OTEL_SERVICE_NAME: omniflux

secret:
  existingSecret: omniflux-prod

resources:
  requests:
    cpu: 100m
    memory: 128Mi
  limits:
    cpu: 500m
    memory: 512Mi
```

Install the release:

```bash
helm upgrade --install omniflux deploy/helm/omniflux \
  --namespace omniflux \
  --create-namespace \
  --values production-values.yaml
```

Check rollout status, probes, and logs:

```bash
kubectl --namespace omniflux get pods,svc,ingress
kubectl --namespace omniflux rollout status deployment/omniflux
kubectl --namespace omniflux logs deployment/omniflux --follow
```

Default values are intended to pass `helm template` checks only; they contain no sensitive values. A real installation must provide external PostgreSQL/Redis addresses and a Secret.

### Install with a chart-generated Secret

Alternatively, let Helm create the Secret:

```bash
helm upgrade --install omniflux deploy/helm/omniflux \
  --namespace omniflux --create-namespace \
  --set image.repository=registry.example.com/omniflux/omniflux \
  --set image.tag=v1.0.0 \
  --set config.OMNIFLUX_BOOTSTRAP_EMAIL=admin@example.com \
  --set secret.data.OMNIFLUX_DATABASE_URL='postgres://USER:PASSWORD@POSTGRES_HOST:5432/omniflux?sslmode=require' \
  --set secret.data.OMNIFLUX_REDIS_ADDR='REDIS_HOST:6379' \
  --set secret.data.OMNIFLUX_MASTER_KEY='BASE64_32_BYTE_MASTER_KEY' \
  --set secret.data.OMNIFLUX_API_KEY_PEPPER='RANDOM_PEPPER_MIN_32_CHARACTERS' \
  --set secret.data.OMNIFLUX_BOOTSTRAP_PASSWORD='STRONG_BOOTSTRAP_PASSWORD'
```

The values are then stored in the Helm release and the cluster Secret. Prefer an external Secret manager, SealedSecrets, or a Secret operator in production; do not put sensitive values in command history, CI logs, or ordinary values files.

## Configure an external master key

Keep all `OMNIFLUX_MASTER_KEY*`, Vault, and AWS KMS variables in a Secret.

### HashiCorp Vault Transit

Run the wrap command with the application image to generate a new 32-byte data key ciphertext. Never record the plaintext data key:

```bash
docker run --rm \
  -e OMNIFLUX_MASTER_KEY_PROVIDER=vault_transit \
  -e OMNIFLUX_VAULT_ADDR='https://vault.example.com:8200' \
  -e OMNIFLUX_VAULT_TOKEN='VAULT_TOKEN' \
  -e OMNIFLUX_TRANSIT_KEY_NAME='omniflux-master-key' \
  registry.example.com/omniflux/omniflux:v1.0.0 \
  master-key wrap
```

The Vault Transit response `vault:v1:...` is Base64 encoded again before it becomes `OMNIFLUX_MASTER_KEY_CIPHERTEXT`. Use the complete assignment value printed by the command; do not strip the outer Base64 layer:

```yaml
secret:
  existingSecret: omniflux-prod
```

```bash
kubectl --namespace omniflux create secret generic omniflux-prod \
  --from-literal=OMNIFLUX_MASTER_KEY_PROVIDER=vault_transit \
  --from-literal=OMNIFLUX_MASTER_KEY_CIPHERTEXT='BASE64_WRAPPED_VAULT_CIPHERTEXT' \
  --from-literal=OMNIFLUX_VAULT_ADDR='https://vault.example.com:8200' \
  --from-literal=OMNIFLUX_VAULT_TOKEN='VAULT_TOKEN' \
  --from-literal=OMNIFLUX_TRANSIT_KEY_NAME='omniflux-master-key' \
  --dry-run=client -o yaml | kubectl apply -f -
```

If Vault Agent injects a token, set `OMNIFLUX_VAULT_TOKEN_ENV` to the environment-variable name that contains it, such as `VAULT_TOKEN`; do not configure two token sources at the same time.

### AWS KMS

Prefer IRSA, EKS Pod Identity, or a node IAM role for AWS credentials. Put the non-sensitive region in `config`:

```yaml
config:
  AWS_REGION: us-east-1
```

Store the wrapped key and optional Key ID in the Secret:

```bash
kubectl --namespace omniflux create secret generic omniflux-prod \
  --from-literal=OMNIFLUX_MASTER_KEY_PROVIDER=aws_kms \
  --from-literal=OMNIFLUX_MASTER_KEY_CIPHERTEXT='BASE64_WRAPPED_AWS_KMS_CIPHERTEXT' \
  --from-literal=OMNIFLUX_AWS_KMS_KEY_ID='arn:aws:kms:us-east-1:ACCOUNT_ID:key/KEY_ID'
```

The wrap command requires an AWS KMS Key ID. The Key ID is optional for startup Decrypt. Do not fall back to a static master key when external KMS decryption fails.

::: danger Master-key rotation
Every replica must use the same `OMNIFLUX_MASTER_KEY_CIPHERTEXT`, PostgreSQL, and Redis. If the data key changes, existing ciphertext in the database can no longer be decrypted. Before rotating or changing KMS providers, retain the old ciphertext and KMS key material and prepare a rollback plan.
:::

GCP KMS and Azure Key Vault are not supported in this release and are planned for later versions.

## Optional resources and ingress

These features are disabled by default so the chart does not depend on missing CRDs:

| Values | Description |
| :--- | :--- |
| `ingress.enabled` | Create a `networking.k8s.io/v1` Ingress |
| `pdb.enabled` | Create a `policy/v1` PodDisruptionBudget |
| `autoscaling.enabled` | Create an `autoscaling/v2` CPU HPA |
| `serviceMonitor.enabled` | Create a Prometheus Operator ServiceMonitor for `/metrics` |
| `resources` | Container requests and limits |
| `nodeSelector`, `tolerations`, `affinity` | Scheduling constraints |

Example overrides:

```yaml
ingress:
  enabled: true
  className: nginx
  hosts:
    - host: omniflux.example.com
      path: /
      pathType: Prefix
  tls:
    - hosts:
        - omniflux.example.com
      secretName: omniflux-tls

pdb:
  enabled: true
  minAvailable: 1

autoscaling:
  enabled: true
  minReplicas: 2
  maxReplicas: 10
  targetCPUUtilizationPercentage: 80

serviceMonitor:
  enabled: true
  additionalLabels:
    release: kube-prometheus-stack
```

After introducing an Ingress, plan the HTTPS proxy trust boundary. Add only proxies inside that boundary to `config.OMNIFLUX_TRUSTED_PROXIES`. Disable proxy buffering for Server-Sent Events.

## Upgrade

```bash
helm upgrade omniflux deploy/helm/omniflux \
  --namespace omniflux \
  --values production-values.yaml
kubectl --namespace omniflux rollout status deployment/omniflux
```

Changes to a chart-generated ConfigMap or Secret update Pod annotations and trigger a rollout. Updating the content of an external Secret referenced by `secret.existingSecret` does not restart Pods automatically. Restart after the update:

```bash
kubectl --namespace omniflux rollout restart deployment/omniflux
```

## Uninstall

```bash
helm uninstall omniflux --namespace omniflux
```

Uninstall removes Kubernetes resources created by the chart, including its generated Secret. It does not remove external PostgreSQL/Redis, external Secrets, or database data. Confirm that writes have stopped and retain PostgreSQL, master-key, and wrapped-key backups before deletion.

## Values reference

| Values | Default | Description |
| :--- | :--- | :--- |
| `replicaCount` | `1` | Deployment replicas |
| `image.repository` | `omniflux` | Container image repository |
| `image.tag` | Chart `appVersion` | Container image tag |
| `image.pullPolicy` | `IfNotPresent` | Image pull policy |
| `imagePullSecrets` | `[]` | Private registry credentials |
| `serviceAccount.create` | `true` | Create a ServiceAccount |
| `serviceAccount.annotations` | `{}` | IRSA or EKS Pod Identity annotations |
| `service.type` | `ClusterIP` | Service type |
| `service.port` | `8080` | Service port |
| `config` | See `values.yaml` | Non-sensitive environment variables; keys must be container variable names |
| `secret.existingSecret` | `""` | Existing Secret name; disables chart-generated Secret |
| `secret.data` | Empty sensitive values | Data for a chart-generated Secret; empty strings are not rendered |
| `secret.keys` | Same-name mapping | Mapping from container variable names to Secret keys |
| `probes.readiness` | `/readyz` | Readiness path and timing |
| `probes.liveness` | `/livez` | Liveness path and timing |
| `resources` | Requests/limits | Container resources |
| `ingress` | Disabled | Ingress className, annotations, hosts, and TLS |
| `pdb` | Disabled | PodDisruptionBudget |
| `autoscaling` | Disabled | CPU HorizontalPodAutoscaler |
| `serviceMonitor` | Disabled | Prometheus ServiceMonitor |



