{{- define "drapi-webhook.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "drapi-webhook.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- define "drapi-webhook.labels" -}}
app.kubernetes.io/name: {{ include "drapi-webhook.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" }}
{{- end -}}

{{- define "drapi-webhook.selectorLabels" -}}
app.kubernetes.io/name: {{ include "drapi-webhook.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "drapi-webhook.selfSignedIssuer" -}}
{{ printf "%s-selfsign" (include "drapi-webhook.fullname" .) }}
{{- end -}}

{{- define "drapi-webhook.rootCAIssuer" -}}
{{ printf "%s-ca" (include "drapi-webhook.fullname" .) }}
{{- end -}}

{{- define "drapi-webhook.rootCACertificate" -}}
{{ printf "%s-ca" (include "drapi-webhook.fullname" .) }}
{{- end -}}

{{- define "drapi-webhook.servingCertificate" -}}
{{ printf "%s-webhook-tls" (include "drapi-webhook.fullname" .) }}
{{- end -}}
