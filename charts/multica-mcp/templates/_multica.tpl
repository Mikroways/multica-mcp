{{/*
Helpers of multica-mcp. They are not part of mw-helm-starter: _helpers.tpl
keeps the starter helpers only.
*/}}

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

{{/* "true" when the pods mount the CA bundle of RDS (database.tls.mode verify-full). */}}
{{- define "multica-mcp.dbCAMounted" -}}
{{- if eq (toString .Values.database.tls.mode) "verify-full" }}true{{ end -}}
{{- end }}

{{/*
"true" when the pods keep the extra volume or volume mount with this name.
Change made to the starter: with database.tls.mode require, the volume db-ca
(CA bundle of RDS) is not used.
*/}}
{{- define "multica-mcp.keepVolume" -}}
{{- if or (ne (toString .name) "db-ca") (include "multica-mcp.dbCAMounted" .root) }}true{{ end -}}
{{- end }}

{{/* Name of the ConfigMap with the CA bundle of RDS. */}}
{{- define "multica-mcp.dbCAConfigMapName" -}}
{{- required "database.tls.caConfigMap is required (CA bundle of RDS, for sslmode=verify-full)" .Values.database.tls.caConfigMap -}}
{{- end }}

{{/*
Database connection of the server and of the cleanup job: a YAML list of
environment variables, from the Secret and the ConfigMap of db-operator.
The password is never in a value of the chart.
*/}}
{{- define "multica-mcp.databaseEnv" -}}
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
  value: {{ .Values.database.tls.mode | quote }}
{{- if eq (toString .Values.database.tls.mode) "require" }}
- name: PGCHANNELBINDING
  value: {{ .Values.database.tls.channelBinding | quote }}
{{- end }}
{{- if include "multica-mcp.dbCAMounted" . }}
- name: PGSSLROOTCERT
  value: /etc/multica-mcp/db-ca/rds-ca.pem
{{- end }}
{{- end }}

{{/*
Checks of the values. They run from templates/validate.yaml, before any object.
*/}}
{{- define "multica-mcp.validate" -}}
{{- $env := dig "app" "config" "env" dict (default dict .Values.containers) -}}
{{- if not (get $env "MCP_RESOURCE_URL") }}
{{- fail "containers.app.config.env.MCP_RESOURCE_URL is required (public URL ending in /mcp)" }}
{{- end }}
{{- /* With or without Ingress: with a Gateway (httpRoute), the TLS is in the
listener and the chart does not see it. */}}
{{- if not (hasPrefix "https://" (toString (get $env "MCP_RESOURCE_URL"))) }}
{{- fail "containers.app.config.env.MCP_RESOURCE_URL must start with https://: the MCP is published only with TLS" }}
{{- end }}
{{- if not (get $env "OIDC_ISSUER") }}
{{- fail "containers.app.config.env.OIDC_ISSUER is required (issuer of the authorization server)" }}
{{- end }}
{{- if not (get $env "MULTICA_API_URL") }}
{{- fail "containers.app.config.env.MULTICA_API_URL is required" }}
{{- end }}
{{- /*
MCP_ALLOW_INSECURE=true lets the server use http:// for Keycloak, the JWKS and
Multica, and another PGSSLMODE. It is only for local tests. The chart 0.2.0
did not allow it. Checked: env, config.env and config.secretEnv of every
container of containers, jobs, cronjobs and extraDeployments. Not checked:
extraEnv and extraEnvFrom (free text).
*/}}
{{- $sources := list (dict "owner" "containers" "containers" .Values.containers) }}
{{- range $kind := list "jobs" "cronjobs" "extraDeployments" }}
{{- range $name, $spec := (get $.Values $kind) }}
{{- $sources = append $sources (dict "owner" (printf "%s.%s.containers" $kind $name) "containers" (default dict $spec).containers) }}
{{- end }}
{{- end }}
{{- range $source := $sources }}
{{- range $container, $spec := (default dict $source.containers) }}
{{- $spec = default dict $spec }}
{{- $places := dict "env" (default dict $spec.env) "config.env" (dig "config" "env" dict $spec) "config.secretEnv" (dig "config" "secretEnv" dict $spec) }}
{{- range $place := list "env" "config.env" "config.secretEnv" }}
{{- $vars := default dict (get $places $place) }}
{{- range $tlsVar, $tlsValue := dict "PGSSLMODE" "database.tls.mode" "PGSSLROOTCERT" "database.tls.mode" "PGCHANNELBINDING" "database.tls.channelBinding" }}
{{- if hasKey $vars $tlsVar }}
{{- fail (printf "%s is set by %s, not in %s.%s.%s" $tlsVar $tlsValue $source.owner $container $place) }}
{{- end }}
{{- end }}
{{- if hasKey $vars "MCP_ALLOW_INSECURE" }}
{{- if ne (toString (get $vars "MCP_ALLOW_INSECURE")) "false" }}
{{- fail (printf "MCP_ALLOW_INSECURE must be \"false\" in %s.%s.%s: it allows http:// and another PGSSLMODE, only for local tests" $source.owner $container $place) }}
{{- end }}
{{- end }}
{{- end }}
{{- end }}
{{- end }}
{{- if not (has (toString .Values.database.tls.mode) (list "verify-full" "require")) }}
{{- fail (printf "database.tls.mode must be verify-full or require, not %q: the other modes do not encrypt, or do not make sure that the connection is encrypted" (toString .Values.database.tls.mode)) }}
{{- end }}
{{- if not (has (toString .Values.database.tls.channelBinding) (list "require" "disable")) }}
{{- fail (printf "database.tls.channelBinding must be require or disable, not %q" (toString .Values.database.tls.channelBinding)) }}
{{- end }}
{{- if .Values.autoscaling.enabled }}
{{- fail "autoscaling.enabled is not supported: the MCP sessions live in memory, keep one replica" }}
{{- end }}
{{- if .Values.ingress.enabled }}
{{- if not .Values.ingress.hosts }}
{{- fail "ingress.hosts is required when ingress.enabled is true" }}
{{- end }}
{{- range $i, $host := .Values.ingress.hosts }}
{{- if not (tpl (toString $host.host) $) }}
{{- fail (printf "ingress.hosts[%d].host is required: an empty host accepts every host" $i) }}
{{- end }}
{{- if not $host.paths }}
{{- fail (printf "ingress.hosts[%d].paths is required: write /mcp and /.well-known/oauth-protected-resource (see the README, section Ingress)" $i) }}
{{- end }}
{{- end }}
{{- /* The MCP is published only with TLS: every host needs a TLS entry. */}}
{{- if not .Values.ingress.tls }}
{{- fail "ingress.tls is required when ingress.enabled is true: the MCP is published only with TLS" }}
{{- end }}
{{- $tlsHosts := list }}
{{- range $i, $tls := .Values.ingress.tls }}
{{- if not $tls.secretName }}
{{- fail (printf "ingress.tls[%d].secretName is required: without it, the controller uses its default certificate" $i) }}
{{- end }}
{{- range $tls.hosts }}
{{- $tlsHosts = append $tlsHosts (tpl (toString .) $) }}
{{- end }}
{{- end }}
{{- range .Values.ingress.hosts }}
{{- $name := tpl (toString .host) $ }}
{{- if not (has $name $tlsHosts) }}
{{- fail (printf "ingress.tls has no entry for the host %s: the MCP is published only with TLS" $name) }}
{{- end }}
{{- end }}
{{- end }}
{{- end }}
