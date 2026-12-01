# Kubernetes Helm 部署

仓库内的官方 Chart 位于 `deploy/helm/omniflux`，用于把 Omniflux 部署为 Kubernetes Deployment、Service 和可选 Ingress、PDB、HPA 与 ServiceMonitor。Chart 不打包 PostgreSQL 或 Redis；生产环境必须准备外部 PostgreSQL、Redis 和应用 Secret。多副本必须连接同一 PostgreSQL、Redis，并使用同一主密钥配置。

## 前提

| 组件 | 要求 |
| :--- | :--- |
| Kubernetes | 1.25+；启用 ServiceMonitor 时需已安装 Prometheus Operator CRD |
| Helm | 3.x |
| 镜像 | 已推送到集群可访问的镜像仓库 |
| PostgreSQL | 16+，已有数据库、账号和迁移后的库结构 |
| Redis | 7.0+，所有副本可达 |
| Secret | 数据库连接串、Redis 地址、pepper、主密钥或外部 KMS 配置 |

Omniflux 首次启动会执行迁移并创建初始管理员。升级镜像前请先备份数据库；不要把同一个数据库给不同主密钥的多个 release 使用。

## 准备镜像

如果还没有镜像，先在仓库根目录构建并推送：

```bash
docker build -t registry.example.com/omniflux/omniflux:v1.0.0 .
docker push registry.example.com/omniflux/omniflux:v1.0.0
```

把示例中的仓库、标签和域名替换为实际值。

## 准备应用 Secret

生产环境优先使用外部 Secret 管理系统创建 Secret。以下命令只保存占位符，替换后再执行：

```bash
kubectl create namespace omniflux

kubectl --namespace omniflux create secret generic omniflux-prod \
  --from-literal=OMNIFLUX_DATABASE_URL='postgres://USER:PASSWORD@POSTGRES_HOST:5432/omniflux?sslmode=require' \
  --from-literal=OMNIFLUX_REDIS_ADDR='REDIS_HOST:6379' \
  --from-literal=OMNIFLUX_MASTER_KEY='BASE64_32_BYTE_MASTER_KEY' \
  --from-literal=OMNIFLUX_API_KEY_PEPPER='RANDOM_PEPPER_MIN_32_CHARACTERS' \
  --from-literal=OMNIFLUX_BOOTSTRAP_PASSWORD='STRONG_BOOTSTRAP_PASSWORD'
```

已有 Secret 不要求使用上述键名。可以在 values 里通过 `secret.keys` 把 Omniflux 环境变量映射到实际键名。示例覆盖五个键名；其余敏感变量默认仍按同名键注入，未在 Secret 中提供的键会由应用按缺失配置报错：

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

创建初始管理员时，非敏感邮箱放在普通 values 的 `config.OMNIFLUX_BOOTSTRAP_EMAIL`。用户表非空后，bootstrap 邮箱与密码会被忽略。

## 安装

创建 `production-values.yaml`：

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

执行安装：

```bash
helm upgrade --install omniflux deploy/helm/omniflux \
  --namespace omniflux \
  --create-namespace \
  --values production-values.yaml
```

检查滚动状态、探针和日志：

```bash
kubectl --namespace omniflux get pods,svc,ingress
kubectl --namespace omniflux rollout status deployment/omniflux
kubectl --namespace omniflux logs deployment/omniflux --follow
```

默认 values 只用于 `helm template` 渲染检查，没有敏感默认值。真实安装必须提供外部 PostgreSQL/Redis 地址和 Secret。

### 使用 Chart 生成 Secret 安装

也可以让 Chart 创建 Secret：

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

这个方式会把值保存在 Helm release 和集群 Secret 中。生产环境优先使用外部 Secret、SealedSecrets 或 Secret Operator，避免敏感值进入命令历史、CI 日志或普通 values 文件。

## 配置外部主密钥

Chart 的所有 `OMNIFLUX_MASTER_KEY*`、Vault 和 AWS KMS 变量都应放在 Secret 中。

### HashiCorp Vault Transit

先用应用镜像执行 wrap 命令生成新的 32 字节数据密钥密文；不要记录明文数据密钥：

```bash
docker run --rm \
  -e OMNIFLUX_MASTER_KEY_PROVIDER=vault_transit \
  -e OMNIFLUX_VAULT_ADDR='https://vault.example.com:8200' \
  -e OMNIFLUX_VAULT_TOKEN='VAULT_TOKEN' \
  -e OMNIFLUX_TRANSIT_KEY_NAME='omniflux-master-key' \
  registry.example.com/omniflux/omniflux:v1.0.0 \
  master-key wrap
```

Vault Transit 返回的 `vault:v1:...` 字符串会整体再做一次 Base64，作为 `OMNIFLUX_MASTER_KEY_CIPHERTEXT`。注入 Pod Secret 时使用命令输出的赋值值，不要手动去掉外层 Base64：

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

如果使用 Vault Agent 或其他机制注入令牌，可以把 `OMNIFLUX_VAULT_TOKEN_ENV` 设置为存放令牌的环境变量名，例如 `VAULT_TOKEN`，不要同时保存两个令牌来源。

### AWS KMS

AWS 凭据与区域优先使用 IRSA、EKS Pod Identity 或节点 IAM 角色。非敏感区域可放在 `config`：

```yaml
config:
  AWS_REGION: us-east-1
```

Secret 中保存 wrapped key 和可选 Key ID：

```bash
kubectl --namespace omniflux create secret generic omniflux-prod \
  --from-literal=OMNIFLUX_MASTER_KEY_PROVIDER=aws_kms \
  --from-literal=OMNIFLUX_MASTER_KEY_CIPHERTEXT='BASE64_WRAPPED_AWS_KMS_CIPHERTEXT' \
  --from-literal=OMNIFLUX_AWS_KMS_KEY_ID='arn:aws:kms:us-east-1:ACCOUNT_ID:key/KEY_ID'
```

wrap 子命令必须提供可用的 AWS KMS Key ID；启动 Decrypt 时 Key ID 可选。不要使用本地环境变量覆盖静态主密钥来回退外部 KMS 失败。

::: danger 主密钥轮换警告
所有副本必须使用相同 `OMNIFLUX_MASTER_KEY_CIPHERTEXT`、PostgreSQL 和 Redis。数据密钥一旦更换，数据库中的旧密文将永久无法解密。轮换或更换 KMS 前必须保留旧密文、旧 KMS 密钥材料，并先完成可回滚的迁移方案。
:::

GCP KMS 与 Azure Key Vault 当前版本不支持，是后续接入方向。

## 可选资源与流量入口

以下开关默认关闭，避免依赖集群中未安装的 CRD：

| values | 说明 |
| :--- | :--- |
| `ingress.enabled` | 生成 `networking.k8s.io/v1` Ingress |
| `pdb.enabled` | 生成 `policy/v1` PodDisruptionBudget |
| `autoscaling.enabled` | 生成 `autoscaling/v2` CPU HPA |
| `serviceMonitor.enabled` | 生成 Prometheus Operator ServiceMonitor，抓取 `/metrics` |
| `resources` | 配置容器 requests/limits |
| `nodeSelector`、`tolerations`、`affinity` | 配置调度约束 |

开启示例：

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

Ingress 后需要按 HTTPS 反向代理规划安全边界；只把实际边界内的代理加入 `config.OMNIFLUX_TRUSTED_PROXIES`。SSE 流式响应要求网关关闭缓冲。

## 升级

```bash
helm upgrade omniflux deploy/helm/omniflux \
  --namespace omniflux \
  --values production-values.yaml
kubectl --namespace omniflux rollout status deployment/omniflux
```

Chart 生成的 ConfigMap 或 Secret 变化会更新 Pod 注解并触发滚动。`secret.existingSecret` 指向的外部 Secret 内容变化不会自动触发重启；更新后执行：

```bash
kubectl --namespace omniflux rollout restart deployment/omniflux
```

## 卸载

```bash
helm uninstall omniflux --namespace omniflux
```

卸载会删除 Chart 创建的 Kubernetes 资源，包括 Chart 生成 Secret；不会删除外部数据库、Redis、已有外部 Secret 或数据库数据。删除资源前确认业务已经停止写入，并保留数据库、主密钥和 wrapped key 备份。

## values 参考

| values | 默认值 | 说明 |
| :--- | :--- | :--- |
| `replicaCount` | `1` | Deployment 副本数 |
| `image.repository` | `omniflux` | 容器镜像仓库 |
| `image.tag` | Chart `appVersion` | 容器镜像标签 |
| `image.pullPolicy` | `IfNotPresent` | 镜像拉取策略 |
| `imagePullSecrets` | `[]` | 私有镜像仓库凭据 |
| `serviceAccount.create` | `true` | 是否创建 ServiceAccount |
| `serviceAccount.annotations` | `{}` | 可放 IRSA/EKS Pod Identity 角色注解 |
| `service.type` | `ClusterIP` | Service 类型 |
| `service.port` | `8080` | Service 端口 |
| `config` | 见 `values.yaml` | 非敏感环境变量；键名必须是容器环境变量名 |
| `secret.existingSecret` | `""` | 已有 Secret 名称；非空时不再生成 Chart Secret |
| `secret.data` | 敏感项为空 | Chart 生成 Secret 的值；空字符串不会渲染键 |
| `secret.keys` | 同名映射 | 容器环境变量到 Secret 键名的映射 |
| `probes.readiness` | `/readyz` | 就绪探针路径与频率 |
| `probes.liveness` | `/livez` | 存活探针路径与频率 |
| `resources` | requests/limits | 容器资源 |
| `ingress` | 关闭 | Ingress、className、annotations、hosts 和 TLS |
| `pdb` | 关闭 | PodDisruptionBudget |
| `autoscaling` | 关闭 | CPU HorizontalPodAutoscaler |
| `serviceMonitor` | 关闭 | Prometheus ServiceMonitor |



