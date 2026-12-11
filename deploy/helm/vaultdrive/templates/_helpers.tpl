{{- define "vaultdrive.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 50 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 50 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "vaultdrive.labels" -}}
app.kubernetes.io/name: vaultdrive
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Values.image.tag | default .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{- end -}}

{{- define "vaultdrive.selector" -}}
app.kubernetes.io/name: vaultdrive
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "vaultdrive.image" -}}
{{- printf "%s/%s:%s" (.ctx.Values.image.registry | trimSuffix "/") .name (.ctx.Values.image.tag | default .ctx.Chart.AppVersion) -}}
{{- end -}}

{{/* The app hosts, as Proton's apps expect them (docs/self-hosting.md, "Proton's web apps"). */}}
{{- define "vaultdrive.hosts" -}}
{{- range list "drive" "account" "calendar" "docs" "docs-editor" "docs-rts" "office" "drive-api" "account-api" "calendar-api" "docs-api" }}
- {{ . }}.{{ $.Values.domain }}
{{- end }}
{{- end -}}
