{{- define "twisty.image" -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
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
