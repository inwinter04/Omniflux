{{/* 展开后的资源基础名称。 */}}
{{- define "omniflux.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Release 级全名；被用户显式覆盖时保持原值。 */}}
{{- define "omniflux.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := include "omniflux.name" . -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* 所有工作负载资源统一使用的标签。 */}}
{{- define "omniflux.labels" -}}
helm.sh/chart: {{ include "omniflux.chart" . }}
{{ include "omniflux.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/* Deployment、PDB、HPA 与 Service 共用的选择器标签。 */}}
{{- define "omniflux.selectorLabels" -}}
app.kubernetes.io/name: {{ include "omniflux.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/* ServiceAccount 名称；禁用创建时必须显式提供已有名称。 */}}
{{- define "omniflux.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "omniflux.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- required "serviceAccount.name is required when serviceAccount.create is false" .Values.serviceAccount.name -}}
{{- end -}}
{{- end -}}

{{/* 敏感环境变量所在 Secret；existingSecret 优先于 Chart 内生成的 Secret。 */}}
{{- define "omniflux.secretName" -}}
{{- if .Values.secret.existingSecret -}}
{{- .Values.secret.existingSecret -}}
{{- else -}}
{{- include "omniflux.fullname" . -}}
{{- end -}}
{{- end -}}

{{/* Chart 名称与版本标签。 */}}
{{- define "omniflux.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" -}}
{{- end -}}