{{- define "multica-mcp.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "multica-mcp.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "multica-mcp.selectorLabels" -}}
app.kubernetes.io/name: {{ include "multica-mcp.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "multica-mcp.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "multica-mcp.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "multica-mcp.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "multica-mcp.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/* Name of the Secret with the keys of the server. */}}
{{- define "multica-mcp.keysSecretName" -}}
{{- if .Values.keys.create -}}
{{- printf "%s-keys" (include "multica-mcp.fullname" .) -}}
{{- else -}}
{{- required "keys.existingSecret is required (or keys.create=true)" .Values.keys.existingSecret -}}
{{- end -}}
{{- end }}

{{/* Name of the Secret with the database credentials. */}}
{{- define "multica-mcp.dbSecretName" -}}
{{- if .Values.database.secretName -}}
{{- .Values.database.secretName -}}
{{- else if .Values.database.dbOperator.create -}}
{{- printf "%s-db-credentials" (include "multica-mcp.fullname" .) -}}
{{- else -}}
{{- required "database.secretName is required (or database.dbOperator.create=true)" "" -}}
{{- end -}}
{{- end }}

{{/* Name of the ConfigMap with the database host and port. */}}
{{- define "multica-mcp.dbConfigMapName" -}}
{{- .Values.database.configMapName | default (include "multica-mcp.dbSecretName" .) -}}
{{- end }}

{{/* Environment of the server and of the cleanup job. */}}
{{- define "multica-mcp.env" -}}
- name: MCP_RESOURCE_URL
  value: {{ required "config.resourceURL is required (public URL ending in /mcp)" .Values.config.resourceURL | quote }}
- name: OIDC_ISSUER
  value: {{ .Values.config.oidc.issuer | quote }}
{{- with .Values.config.oidc.jwksURL }}
- name: OIDC_JWKS_URL
  value: {{ . | quote }}
{{- end }}
- name: OIDC_AUDIENCE
  value: {{ .Values.config.oidc.audience | quote }}
- name: OIDC_ALLOWED_AZP
  value: {{ join "," .Values.config.oidc.allowedAZP | quote }}
- name: OIDC_ALLOWED_ALGS
  value: {{ join "," .Values.config.oidc.allowedAlgs | quote }}
- name: MCP_SCOPES_SUPPORTED
  value: {{ join "," .Values.config.scopesSupported | quote }}
- name: LOG_LEVEL
  value: {{ .Values.config.logLevel | quote }}
- name: MCP_SESSION_TIMEOUT
  value: {{ .Values.config.sessionTimeout | quote }}
- name: MCP_CONFIRMATION_FALLBACK
  value: {{ .Values.confirmation.fallback | quote }}
- name: MULTICA_API_URL
  value: {{ required "multica.apiURL is required" .Values.multica.apiURL | quote }}
- name: MCP_KEYS_DIR
  value: /etc/multica-mcp/keys
- name: STORE_DRIVER
  value: postgres
{{- if .Values.database.host }}
- name: PGHOST
  value: {{ .Values.database.host | quote }}
{{- else }}
- name: PGHOST
  valueFrom:
    configMapKeyRef:
      name: {{ include "multica-mcp.dbConfigMapName" . }}
      key: {{ .Values.database.keys.host }}
{{- end }}
{{- if .Values.database.port }}
- name: PGPORT
  value: {{ .Values.database.port | quote }}
{{- else }}
- name: PGPORT
  valueFrom:
    configMapKeyRef:
      name: {{ include "multica-mcp.dbConfigMapName" . }}
      key: {{ .Values.database.keys.port }}
{{- end }}
- name: PGDATABASE
  valueFrom:
    secretKeyRef:
      name: {{ include "multica-mcp.dbSecretName" . }}
      key: {{ .Values.database.keys.database }}
- name: PGUSER
  valueFrom:
    secretKeyRef:
      name: {{ include "multica-mcp.dbSecretName" . }}
      key: {{ .Values.database.keys.user }}
- name: PGPASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ include "multica-mcp.dbSecretName" . }}
      key: {{ .Values.database.keys.password }}
- name: PGSSLMODE
  value: verify-full
- name: PGSSLROOTCERT
  value: /etc/multica-mcp/db-ca/{{ .Values.database.tls.caKey }}
{{- end }}

{{/* Volume mounts of the server and of the cleanup job. */}}
{{- define "multica-mcp.volumeMounts" -}}
- name: keys
  mountPath: /etc/multica-mcp/keys
  readOnly: true
- name: db-ca
  mountPath: /etc/multica-mcp/db-ca
  readOnly: true
{{- end }}

{{/* Volumes of the server and of the cleanup job. */}}
{{- define "multica-mcp.volumes" -}}
- name: keys
  secret:
    secretName: {{ include "multica-mcp.keysSecretName" . }}
    defaultMode: 0440
    items:
      - key: encryption_keys
        path: encryption_keys
      - key: confirmation_hmac_key
        path: confirmation_hmac_key
      - key: email_hmac_key
        path: email_hmac_key
- name: db-ca
  configMap:
    name: {{ required "database.tls.caConfigMap is required (CA bundle of RDS, for sslmode=verify-full)" .Values.database.tls.caConfigMap }}
    items:
      - key: {{ .Values.database.tls.caKey }}
        path: {{ .Values.database.tls.caKey }}
{{- end }}
