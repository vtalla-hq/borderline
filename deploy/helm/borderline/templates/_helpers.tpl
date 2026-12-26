{{- define "borderline.testNamespace" -}}
{{- $ns := required "testNamespace is required" .Values.testNamespace -}}
{{- if eq $ns .Release.Namespace -}}
{{- fail "testNamespace must not be the release namespace: Borderline would test itself, and its database password would sit beside the app" -}}
{{- end -}}
{{- $ns -}}
{{- end -}}

{{- define "borderline.labels" -}}
app.kubernetes.io/name: borderline
app.kubernetes.io/component: {{ . }}
{{- end -}}

{{- define "borderline.podSecurity" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile: { type: RuntimeDefault }
{{- end -}}

{{- define "borderline.containerSecurity" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities: { drop: [ALL] }
{{- end -}}

{{- define "borderline.sensorArgs" -}}
- --namespace={{ include "borderline.testNamespace" . }}
- --collector=borderline-collector.{{ .Release.Namespace }}.svc:7443
- --tls-ca=/etc/borderline/tls/ca.crt
- --tls-cert=/etc/borderline/tls/tls.crt
- --tls-key=/etc/borderline/tls/tls.key
{{- end -}}
