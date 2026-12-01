# Omniflux Helm Chart

这个 Chart 部署 Omniflux HTTP 服务。它不包含 PostgreSQL 与 Redis；生产安装必须连接外部服务，多副本也必须共享同一组外部服务。

## 使用前

1. 准备 Kubernetes 1.25+ 与 Helm 3。
2. 构建并推送 Omniflux 镜像，然后设置 `image.repository` 与 `image.tag`。
3. 准备 PostgreSQL、Redis、主密钥和必需的应用 Secret。

## 生成或引用 Secret

### 方式一：引用已有 Secret

```bash
kubectl create namespace omniflux
kubectl --namespace omniflux create secret generic omniflux-prod \
  --from-literal=OMNIFLUX_DATABASE_URL='postgres://user:password@postgres-host:5432/omniflux?sslmode=require' \
  --from-literal=OMNIFLUX_REDIS_ADDR='redis-host:6379' \
  --from-literal=OMNIFLUX_MASTER_KEY='<base64-encoded-32-byte-key>' \
  --from-literal=OMNIFLUX_API_KEY_PEPPER='<random-pepper-at-least-32-characters>' \
  --from-literal=OMNIFLUX_BOOTSTRAP_PASSWORD='<strong-bootstrap-password>'
```

已有 Secret 的键名可通过 `secret.keys` 映射，例如：

```yaml
secret:
  existingSecret: omniflux-prod
  keys:
    OMNIFLUX_DATABASE_URL: DATABASE_URL
    OMNIFLUX_REDIS_ADDR: REDIS_ADDR
```

示例只覆盖两个键名；其余敏感变量默认仍按同名键注入。不要在 `config` 中放敏感值。

### 方式二：由 values 生成 Secret

```bash
helm upgrade --install omniflux deploy/helm/omniflux \
  --namespace omniflux --create-namespace \
  --set image.repository=registry.example.com/omniflux \
  --set image.tag=1.0.0 \
  --set secret.data.OMNIFLUX_DATABASE_URL='postgres://user:password@postgres-host:5432/omniflux?sslmode=require' \
  --set secret.data.OMNIFLUX_REDIS_ADDR='redis-host:6379' \
  --set secret.data.OMNIFLUX_MASTER_KEY='<base64-encoded-32-byte-key>' \
  --set secret.data.OMNIFLUX_API_KEY_PEPPER='<random-pepper-at-least-32-characters>' \
  --set secret.data.OMNIFLUX_BOOTSTRAP_PASSWORD='<strong-bootstrap-password>'
```

这些值会写入 Helm release 和 Secret。生产环境优先使用外部 Secret 管理、SealedSecrets 或 Secret Operator，不要把敏感值留在命令历史或普通 values 文件中。

## 主密钥托管

默认 `OMNIFLUX_MASTER_KEY_PROVIDER=static`，使用 `OMNIFLUX_MASTER_KEY`。外部 KMS 模式使用这些 Secret 键：

| 变量 | 用途 |
| --- | --- |
| `OMNIFLUX_MASTER_KEY_PROVIDER` | `static`、`vault_transit` 或 `aws_kms` |
| `OMNIFLUX_MASTER_KEY_CIPHERTEXT` | Base64 编码的 wrapped master key |
| `OMNIFLUX_VAULT_ADDR` | HashiCorp Vault 地址 |
| `OMNIFLUX_VAULT_TOKEN` | Vault 令牌，或改用 `OMNIFLUX_VAULT_TOKEN_ENV` |
| `OMNIFLUX_VAULT_TOKEN_ENV` | 存放 Vault 令牌的环境变量名 |
| `OMNIFLUX_TRANSIT_KEY_NAME` | Vault Transit key 名称 |
| `OMNIFLUX_AWS_KMS_KEY_ID` | AWS KMS key ID/ARN；wrap 必填，Decrypt 可选 |

AWS 凭据与区域优先使用 Pod 的 IAM 角色（IRSA/EKS Pod Identity）。如必须使用静态凭据，可注入 `AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY` 和 `AWS_SESSION_TOKEN`；非敏感的 `AWS_REGION` 放入 `config`。

## 常用 values

| values | 默认值 | 说明 |
| --- | --- | --- |
| `replicaCount` | `1` | Deployment 副本数 |
| `image.repository` / `image.tag` | `omniflux` / Chart `appVersion` | 应用镜像 |
| `imagePullSecrets` | `[]` | 私有仓库凭据引用 |
| `service.type` / `service.port` | `ClusterIP` / `8080` | 应用 Service |
| `config` | 见 `values.yaml` | 非敏感环境变量，键名必须是容器环境变量名 |
| `secret.existingSecret` | `""` | 设置后引用已有 Secret，并停止生成内置 Secret |
| `secret.data` | 空敏感值 | 生成 Secret 时的敏感值；空字符串不渲染 |
| `secret.keys` | 环境变量同名键 | 环境变量到已有 Secret 键名的映射 |
| `ingress.enabled` | `false` | 开启后按 `ingress.hosts` 生成 Ingress |
| `pdb.enabled` | `false` | 开启 PodDisruptionBudget |
| `autoscaling.enabled` | `false` | 开启 CPU HorizontalPodAutoscaler |
| `serviceMonitor.enabled` | `false` | 需要集群已安装 Prometheus Operator CRD |
| `resources` | requests/limits | 容器资源请求与限制 |
| `nodeSelector` / `tolerations` / `affinity` | 空 | 调度约束 |

## 开关组合示例

```bash
# 只验证渲染，不部署。
helm template omniflux deploy/helm/omniflux

# 开启 Ingress、HPA、PDB 与 ServiceMonitor。
helm template omniflux deploy/helm/omniflux \
  --set ingress.enabled=true \
  --set ingress.className=nginx \
  --set ingress.hosts[0].host=omniflux.example.com \
  --set pdb.enabled=true \
  --set autoscaling.enabled=true \
  --set serviceMonitor.enabled=true

# 引用已有 Secret。
helm template omniflux deploy/helm/omniflux \
  --set secret.existingSecret=omniflux-prod
```

## 安装、升级与卸载

```bash
helm upgrade --install omniflux deploy/helm/omniflux \
  --namespace omniflux --create-namespace --values production-values.yaml

helm upgrade omniflux deploy/helm/omniflux \
  --namespace omniflux --values production-values.yaml

helm uninstall omniflux --namespace omniflux
```

`helm uninstall` 会删除 Chart 生成的 Secret、ConfigMap、Service 和 Deployment；不会删除外部 PostgreSQL/Redis 数据，也不会删除 `secret.existingSecret` 指向的外部 Secret。
