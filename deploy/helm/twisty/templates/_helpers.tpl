{{- define "twisty.image" -}}
{{- $default := ternary "latest" .Chart.AppVersion (eq .Chart.AppVersion "0.0.0") -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default $default }}
{{- end -}}

{{- define "twisty.labels" -}}
app.kubernetes.io/name: twisty
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end -}}

{{- define "twisty.selector" -}}
app.kubernetes.io/name: twisty
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "twisty.valhallaUrl" -}}
{{- if .Values.geo.enabled -}}http://{{ .Release.Name }}-valhalla:8002{{- else -}}{{ .Values.valhallaUrl }}{{- end -}}
{{- end -}}

{{- define "twisty.overpassUrl" -}}
{{- if .Values.geo.enabled -}}http://{{ .Release.Name }}-overpass/api/interpreter{{- else -}}{{ .Values.overpassUrl }}{{- end -}}
{{- end -}}

{{/* Pod scheduling constraints shared by every long-running pod. */}}
{{- define "twisty.scheduling" -}}
{{- with .Values.nodeSelector }}
nodeSelector:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .Values.affinity }}
affinity:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .Values.tolerations }}
tolerations:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end -}}
