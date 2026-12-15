# Chart `multica-mcp`

Esta página es para quien mantiene el chart de Helm del servidor MCP remoto para Multica. Dice de dónde sale el chart y qué cambia sobre el starter.

Para desplegar, leé el [README del repo](../../README.md#desplegar-con-helm): tiene los valores obligatorios, las claves y el Ingress. La sección [Values](#values) lista cada valor con su comentario de [`values.yaml`](values.yaml).

`helm-docs` genera este archivo desde `README.md.gotmpl` y los comentarios `# --` de `values.yaml`. No edites `README.md`: editá `README.md.gotmpl` o `values.yaml` y corré `helm-docs` (sección [Tests](#tests)).

## Origen

El chart sale del starter `multiple-containers` de [Mikroways/mw-helm-starter](https://github.com/Mikroways/mw-helm-starter), commit `916cc8ebe2e53d16765bec968f6320848c43ccd6`:

```bash
cd "$(mktemp -d)"
git clone https://github.com/Mikroways/mw-helm-starter.git
git -C mw-helm-starter checkout 916cc8ebe2e53d16765bec968f6320848c43ccd6
helm create multica-mcp -p "$PWD/mw-helm-starter/multiple-containers"
```

Compará `multica-mcp/` con `charts/multica-mcp/` y aplicá los cambios de la tabla siguiente.

| Workload | Clave de `values.yaml` |
|---|---|
| Servidor (`Deployment`) | `containers.app` |
| Job de limpieza (`CronJob`) | `cronjobs.cleanup` |

## Cambios sobre el starter

Para actualizar el chart con una versión nueva del starter, aplicá estos cambios otra vez.

| Archivo | Cambio | Motivo |
|---|---|---|
| `templates/_container.tpl` | Clave `extraEnv`: lista YAML de variables, con `tpl`. | El starter no tiene `valueFrom`. Las credenciales de db-operator llegan con `secretKeyRef` y `configMapKeyRef`. |
| `templates/deployment.yaml`, `cronjob.yaml`, `job.yaml`, `extra_deployment.yaml` | `extraVolumes` pasa por `tpl`. | El nombre del Secret de claves y del ConfigMap del CA de RDS sale de los values. |
| `templates/deployment.yaml`, `cronjob.yaml`, `job.yaml`, `extra_deployment.yaml`, `_container.tpl` | Con `database.tls.mode: require`, no rinden el volumen ni el montaje `db-ca` (helper `multica-mcp.keepVolume`). | Con `require` no hay CA de RDS: el ConfigMap puede no existir. |
| `templates/cronjob.yaml`, `job.yaml` | Labels `name`, `instance` y `component` en el pod. | La NetworkPolicy selecciona el pod del job de limpieza. El `component` es distinto del selector del Service. |
| `templates/deployment.yaml` | Anotación `checksum/keys` con `keys.create: true`. | Un cambio de las claves reinicia el servidor. |
| `templates/cronjob.yaml` | Clave `activeDeadlineSeconds` en el Job. | Con `concurrencyPolicy: Forbid`, un Job colgado bloquea las corridas siguientes. |
| `templates/tests/test-connection.yaml` | Borrado. | Pide `GET /` al puerto `8080`. El servidor no responde `200` en esa ruta. |
| `templates/NOTES.txt` | Reescrito. | Dice dónde está el endpoint MCP y qué rutas quedan en el puerto interno. |
| `Chart.yaml` | `name`, `description`, `version`, `appVersion`, `home`, `sources` y el comentario con el commit del starter. | Datos de multica-mcp. |
| `.helmignore` | Agrega `tests/` y `README.md.gotmpl`. | Los tests de `helm-unittest` y el template de `helm-docs` no van en el paquete. |
| `values.yaml` | Valores de multica-mcp en las claves del starter: `containers.app` (imagen, `config.env`, `extraEnv`, puertos, probes, `extraVolumeMounts`, `resources`), `cronjobs.cleanup`, `extraVolumes`, `service.ports`, `ingress.hosts`, `httpRoute.rules`. Se quita el sidecar `nginx`. Claves propias: `keys`, `database`, `networkPolicy` y `metrics`. | El starter trae valores de ejemplo. |
| `tests/` | Reemplazado por los tests de este chart. | Los tests del starter usan sus propios values (sidecar nginx). |
| `README.md`, `README.md.gotmpl` | `README.md` lo genera `helm-docs` desde `README.md.gotmpl`. | El CI falla si `README.md` no coincide con la salida de `helm-docs`. |
| `values.yaml` (comentarios) | Comentarios en formato `# --` de `helm-docs`, en inglés. | `helm-docs` genera la tabla de la sección [Values](#values). |

Templates propios (no son del starter): `_multica.tpl`, `validate.yaml`, `database.yaml`, `secret-keys.yaml`, `networkpolicy.yaml` y `servicemonitor.yaml`.

### Límite conocido del starter

`config.env` y `config.secretEnv` no aceptan expresiones con `.Values`. `templates/configmap.yaml` y `templates/secret.yaml` llaman a `tpl` con el contenedor como contexto, no con la raíz del chart. Por eso `PGSSLROOTCERT` usa una ruta fija (`/etc/multica-mcp/db-ca/rds-ca.pem`).

## Tests

```bash
helm plugin install https://github.com/helm-unittest/helm-unittest.git --version v1.3.0
helm unittest charts/multica-mcp
```

Los tests están en `tests/`. `.helmignore` los deja fuera del paquete.

Después de cambiar `values.yaml` o `README.md.gotmpl`, generá el README desde la raíz del repo y hacé commit de `README.md`:

```bash
helm-docs --chart-search-root charts
```

La versión de `helm-docs` está en `.tool-versions`. El job "Tests and lint" del CI corre la misma versión y falla si `README.md` cambia.

## Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| autoscaling.enabled | bool | `false` | Not supported: the MCP sessions live in memory. The chart fails if it is true. |
| autoscaling.maxReplicas | int | `1` | Not used: autoscaling is not supported. |
| autoscaling.minReplicas | int | `1` | Not used: autoscaling is not supported. |
| autoscaling.targetCPUUtilizationPercentage | int | `80` | Not used: autoscaling is not supported. |
| autoscaling.targetMemoryUtilizationPercentage | int | `80` | Not used: autoscaling is not supported. |
| containerSecurityContext | object | `{"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"]},"readOnlyRootFilesystem":true}` | Default securityContext of every container, initContainers included. The `securityContext` of a container overrides its first-level keys: a nested key, like `capabilities`, replaces the default as a whole. The defaults meet the PodSecurity `restricted` profile. The root filesystem is read-only: the containers can write only to `/tmp` (see `tmpVolume`) and to their volumes. |
| containers.app | object | Application container fields | Server container (`multica-mcp`, without arguments). |
| containers.app.config | object | See `config.env` | Container configuration using Configmap and / or Secret |
| containers.app.config.env | object | See values.yaml | Configuration of the server, in a ConfigMap. The variables are in the `README.md` at the repository root (section "Configuración"). The cleanup job reads the same ConfigMap. An empty value means the default of the server. **Values requires to be quoted** when is not a string. MCP_ALLOW_INSECURE is only for local tests: the chart fails if it is not "false" here, in `config.secretEnv` or in `env`. The chart does not check `extraEnv` and `extraEnvFrom`. |
| containers.app.config.env.LOG_LEVEL | string | `"info"` | Log level: debug, info, warn or error. |
| containers.app.config.env.MCP_CONFIRMATION_FALLBACK | string | `"off"` | Confirmation before an action that starts an agent. The server asks with MCP elicitation when the Claude client supports it. This is the mode for clients without elicitation. `off`: the actions that start agents do not run (default). `signed`: preview and a signed `confirmacion` of one use. The model can confirm without the user. Text of Multica (a description or a comment by any member or agent) can tell the model to call the tool again with the `confirmacion` it got: then an agent starts another agent and no person confirms. Turn it on only with a written decision of the project owner that accepts this risk. The server fails at start with any other value. |
| containers.app.config.env.MCP_KEYS_DIR | string | `"/etc/multica-mcp/keys"` | Do not change: the chart mounts the keys (`keys`) in this path. PGSSLMODE and PGSSLROOTCERT are not here: the chart sets them from `database.tls.mode`, and fails if they are set here. |
| containers.app.config.env.MCP_RESOURCE_URL | string | `""` | Public URL of the MCP endpoint. Required. It must start with https:// and end in /mcp. |
| containers.app.config.env.MCP_SCOPES_SUPPORTED | string | `"openid,email,multica-mcp"` | `scopes_supported` of the protected resource metadata, separated by commas. |
| containers.app.config.env.MCP_SESSION_TIMEOUT | string | `"30m"` | Maximum time of an MCP session without use. |
| containers.app.config.env.MULTICA_API_URL | string | `""` | Multica API, for example https://api-multica.example.com. The server calls it with the PAT of each user. Required. |
| containers.app.config.env.OIDC_ALLOWED_ALGS | string | `"RS256"` | Signature algorithms allowed for the access token, separated by commas. The server does not accept `none` or `HS*`. |
| containers.app.config.env.OIDC_ALLOWED_AZP | string | `"multica-mcp-claude"` | Client IDs (`azp`) allowed, separated by commas. Must be different from the audience. |
| containers.app.config.env.OIDC_AUDIENCE | string | `"multica-mcp"` | Audience (`aud`) that the access token must have. |
| containers.app.config.env.OIDC_ISSUER | string | `""` | Issuer of the authorization server (the realm of Keycloak), for example https://idp.example.com/realms/acme. Required. |
| containers.app.config.env.OIDC_JWKS_URL | string | `""` | JWKS URL of the issuer. Empty: `<issuer>/protocol/openid-connect/certs`. |
| containers.app.config.env.STORE_DRIVER | string | `"postgres"` | Store of the server: `postgres`. `sqlite` is only for development: the chart has no volume for it. |
| containers.app.config.envAnnotations | object | `{}` | Configmap annotations. Useful for helm hooks / ArgoCD waves |
| containers.app.config.secretEnv | object | `{}` | Sensitive key value pairs, in a Secret, as environment variables. Not used: the keys of the server are files (see `keys`), and the database credentials come from db-operator (see `database`). |
| containers.app.config.secretEnvAnnotations | object | `{}` | Secret annotations. Useful for helm hooks / ArgoCD waves |
| containers.app.env | object | `{}` | Key value pairs created as environment of container pod. This key has a higher precedence than `config.env` and `config.secretEnv`. It allows gotpl expressions. |
| containers.app.extraEnv | string | `"{{- include \"multica-mcp.databaseEnv\" . }}\n"` | String with a YAML list of extra environment variables, as explained by `kubectl explain pod.spec.containers.env`. It is rendered with tpl. Change made to the starter: the starter has no way to use `valueFrom`. Default: the database connection, from the Secret and the ConfigMap of db-operator (see `database`). Not checked for MCP_ALLOW_INSECURE: do not set it here. |
| containers.app.extraEnvFrom | string | `""` | String with a YAML list of extra sources of environment variables, as explained by `kubectl explain pod.spec.containers.envFrom`. It is rendered with tpl, so it allows gotpl expressions. Not checked for MCP_ALLOW_INSECURE: do not set it here. |
| containers.app.extraVolumeMounts | list | `[{"mountPath":"/etc/multica-mcp/keys","name":"keys","readOnly":true},{"mountPath":"/etc/multica-mcp/db-ca","name":"db-ca","readOnly":true}]` | Array of extra volume mounts to be added to the container. Each element can use fields as explained by `kubectl explain pod.spec.containers[].volumeMounts`. Default: the keys of the server and the CA bundle of RDS, read-only. |
| containers.app.image.pullPolicy | string | `"IfNotPresent"` | Image pullPolicy |
| containers.app.image.repository | string | `""` | Image to use for deploying. Use main image.repository when not set |
| containers.app.image.tag | string | `""` | Overrides the image tag whose default is main image:tag or chart appVersion. |
| containers.app.livenessProbe | object | `{"httpGet":{"path":"/healthz","port":"internal"}}` | livenessProbe of the server, on the internal port. |
| containers.app.persistence | object | `{}` | Enable persistence using a PersistentVolumeClaims. Not used: the server keeps its data in Postgres. |
| containers.app.ports | list | `[{"containerPort":8080,"name":"http","protocol":"TCP"},{"containerPort":9090,"name":"internal","protocol":"TCP"}]` | Array of container ports. Each element can use fields as explained by `kubectl explain pod.spec.containers[].ports` |
| containers.app.readinessProbe | object | `{"httpGet":{"path":"/readyz","port":"internal"}}` | readinessProbe of the server: 200 only when the JWKS of Keycloak is loaded and Postgres answers. |
| containers.app.resources | object | `{"limits":{"memory":"128Mi"},"requests":{"cpu":"50m","memory":"64Mi"}}` | Container resources. Origin of the values: local measurement of multica-mcp at commit 2ad5500 (go build, STORE_DRIVER=sqlite): 20 MiB RSS at rest and 23 MiB after 400 requests without a token. There is no load test with open MCP sessions yet. The memory limit leaves room for the sessions in memory (MCP_SESSION_TIMEOUT) and the JWKS cache. Check the values with `kubectl top pod` after the first deployment. No CPU limit: it throttles the server even when the node has free CPU. |
| containers.app.securityContext | object | `{}` | Overrides the first-level keys of `containerSecurityContext`, for example `readOnlyRootFilesystem: false`. A nested key, like `capabilities`, replaces the default as a whole. |
| containers.app.startupProbe | object | `{}` | Define a custom [startupProbe](https://kubernetes.io/docs/tasks/configure-pod-container/configure-liveness-readiness-startup-probes/). |
| cronjobs | object | The cleanup job. | Dictionary of cronjobs. Key is the cronjob name and value repeats a deployment podTemplate adding custom cronjob fields. |
| cronjobs.cleanup | object | Every day at 03:17, with the image, the ConfigMap, the database and the keys of the server. See values.yaml | Removes invalid links and links not used for 90 days, and revokes their PATs in Multica. Use `suspend: true` to stop it. |
| database.configMapName | string | `""` | ConfigMap with the host and port, in the format of db-operator. Default with dbOperator.create: <fullname>-db-credentials. |
| database.dbOperator.cleanup | bool | `false` | Value of `cleanup` in the Database resource of db-operator. |
| database.dbOperator.create | bool | `false` | Create the Database resource (kinda.rocks/v1beta1) of db-operator. |
| database.dbOperator.deletionProtected | bool | `true` | Value of `deletionProtected` in the Database resource of db-operator. |
| database.dbOperator.instance | string | `""` | Name of the DbInstance (RDS) of db-operator. Required with create. |
| database.host | string | `""` | If set, the host and port are these values, not the ConfigMap. |
| database.keys | object | `{"database":"POSTGRES_DB","host":"DB_CONN","password":"POSTGRES_PASSWORD","port":"DB_PORT","user":"POSTGRES_USER"}` | Keys inside the Secret and the ConfigMap. |
| database.port | string | `""` | See `database.host`. |
| database.secretName | string | `""` | Secret and ConfigMap with the credentials, in the format of db-operator. Default with dbOperator.create: <fullname>-db-credentials. |
| database.tls.caConfigMap | string | `""` | ConfigMap with the CA bundle of RDS (for example global-bundle.pem from https://truststore.pki.rds.amazonaws.com/global/global-bundle.pem). Required with mode verify-full. |
| database.tls.caKey | string | `"global-bundle.pem"` | Key of the CA bundle in `caConfigMap`. |
| database.tls.channelBinding | string | `"require"` | PGCHANNELBINDING with mode require: require or disable. Not used with verify-full. `require`: SCRAM authentication is tied to the TLS certificate that the server sent, so a host on the network path cannot act as the database. It needs Postgres 11 or later and a password stored as SCRAM-SHA-256. If not, the server does not start. `disable`: a host on the network path can act as the database. The server logs a warning at start. |
| database.tls.mode | string | `"verify-full"` | PGSSLMODE of the server and of the cleanup job: verify-full or require. `verify-full`: the server verifies the certificate and the host name of Postgres. It needs caConfigMap. `require`: the connection is encrypted, but the server does not verify the certificate of Postgres. The chart does not mount the CA bundle. See channelBinding. The chart fails with another mode. |
| extraDeployments | object | No extra deployments. | Dictionary of extra deployments. Key is the deployment name and value repeats a deployment podTemplate adding custom deployments fields. |
| extraVolumes | list | The Secret of the keys (`keys`) and the ConfigMap with the CA bundle of RDS (`db-ca`). See values.yaml | Array of extra volumes to be added to the pod. Each element can use fields as explained by `kubectl explain pod.spec.volumes`. It is rendered with tpl (change made to the starter). If you change this list, change `cronjobs.cleanup.extraVolumes` too. |
| httpRoute.annotations | object | `{}` | key value pairs for HTTPRoute annotations |
| httpRoute.enabled | bool | `false` | Enable HTTPRoute or not |
| httpRoute.hostnames | list | `[]` | Array of strings, specifying hostnames. Allows gotpl expressions. |
| httpRoute.labels | object | `{}` | key value pairs for HTTPRoute labels |
| httpRoute.parentRefs | list | `[]` | Array of objects, specifying `name:` and optionally `group:`, `kind:`, `namespace:`, `sectionName:` and `port:`, which are all strings except for `port:` which is an integer |
| httpRoute.rules | list | `[{"filters":[],"matches":[{"path":{"type":"Exact","value":"/mcp"}},{"path":{"type":"PathPrefix","value":"/.well-known/oauth-protected-resource"}}]}]` | Array of objects, specifying `matches:` and `filters:`. Each one is an array of objects. Publish only /mcp and /.well-known/oauth-protected-resource. |
| image.pullPolicy | string | `"IfNotPresent"` | Main image pullPolicy defined as default value when a container dont set this value |
| image.repository | string | `"ghcr.io/mikroways/multica-mcp"` | Image of the server. The server and the cleanup job use it. |
| image.tag | string | `""` | Image tag. Empty: the chart appVersion. The publish workflow sets appVersion to the version of the tag, so the chart uses the image of the same version. |
| imagePullSecrets | list | `[]` | Array of objects, each one having key `name:` and value is a secretName. Allows gotpl expressions |
| ingress.annotations | object | `{}` | key value pairs for ingress annotations. A confirmation waits for the user up to 2 minutes without data: set the read and send timeouts above 120 s and turn off the response buffering (README, section "Ingress"). |
| ingress.className | string | `""` | IngressClass name |
| ingress.enabled | bool | `false` | Enable ingress or not |
| ingress.hosts | list | `[{"host":"","paths":[{"path":"/mcp","pathType":"Exact"},{"path":"/.well-known/oauth-protected-resource","pathType":"Prefix"}]}]` | Array of objects, specifying `host:` and `paths:`. Allows gotpl expressions. Set the host: an empty host accepts every host, and the chart fails. Publish only /mcp and /.well-known/oauth-protected-resource. |
| ingress.tls | list | `[]` | Array of objects, specifying `secretName:` and `hosts:`. The last is an array of domains. Allows gotpl expressions. Required with `ingress.enabled`: every host of `ingress.hosts` needs an entry with a `secretName`, or the chart fails. The MCP is published only with TLS. Write the exact host, also with a wildcard certificate: the chart compares the hosts as text and does not accept `*.domain`. |
| initContainers | list | `[]` | Array of initContainers. Each element can use fields as explained by `kubectl explain pod.spec.initContainers[]` |
| jobs | object | No jobs. | Dictionary of jobs. Key is the job name and value repeats a deployment podTemplate adding custom job fields. |
| keys.confirmationHMACKey | string | `""` | HMAC key of the confirmations, with `create`. Base64 of 32 bytes. |
| keys.create | bool | `false` | Or create the Secret from these values (helmfile + SOPS: never in clear in git). |
| keys.emailHMACKey | string | `""` | HMAC key of the emails, with `create`. Base64 of 32 bytes. |
| keys.encryptionKeys | string | `""` | Encryption keys of the Multica PATs, with `create`. JSON: `{"active":"<id>","keys":{"<id>":"<base64 of 32 bytes>"}}` |
| keys.existingSecret | string | `""` | Name of an existing Secret with the keys encryption_keys, confirmation_hmac_key and email_hmac_key. |
| metrics.serviceMonitor.enabled | bool | `false` | Create a ServiceMonitor (Prometheus Operator) for `/metrics` on the internal port. |
| metrics.serviceMonitor.interval | string | `"30s"` | Scrape interval. |
| metrics.serviceMonitor.labels | object | `{}` | Extra labels of the ServiceMonitor, for the selector of Prometheus. |
| networkPolicy.egress | list | `[{"ports":[{"port":443,"protocol":"TCP"},{"port":5432,"protocol":"TCP"}],"to":[{"ipBlock":{"cidr":"0.0.0.0/0"}}]}]` | Other egress: Keycloak (443), Multica (443) and RDS (5432). DNS is always allowed (kube-system, port 53). Use the CIDRs of your network when you know them. |
| networkPolicy.enabled | bool | `false` | Create the NetworkPolicy of the server and of the cleanup job. |
| networkPolicy.ingressFrom | list | `[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"ingress-nginx"}}}]` | Namespaces that can reach the public port (8080): the ingress controller. |
| networkPolicy.metricsFrom | list | `[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"monitoring"}}}]` | Namespaces that can reach the internal port (9090): monitoring. |
| podSecurityContext | object | `{"runAsNonRoot":true,"seccompProfile":{"type":"RuntimeDefault"}}` | Pod securityContext of the Deployment, jobs, cronjobs and extraDeployments. The defaults meet the PodSecurity `restricted` profile. The image sets `USER 65532:65532`: do not set `runAsUser`. |
| replicaCount | int | `1` | Fixed scale used when autoscaling is disabled. Sessions of MCP Streamable HTTP live in memory. Keep one replica. The local limits are per replica. send-code: 1 per user every 60 s, and 4 per minute in total. verify-code (`confirmar_codigo`): 3 per user per minute, and 15 per minute in total. Multica limits send-code to 5 and verify-code to 20 per minute per IP, and all the replicas share the IP. With more than one replica, the global limits stop working: N replicas allow N times the global limit. |
| service.ports | list | `[{"name":"http","port":8080,"protocol":"TCP","targetPort":"http"},{"name":"internal","port":9090,"protocol":"TCP","targetPort":"internal"}]` | Array of service ports. Each element can use fields as explained by `kubectl explain service.spec.ports` |
| service.servicePort | int | `8080` | Port of the Service used by the Ingress and the HTTPRoute: the public port. Never the internal port. |
| service.type | string | `"ClusterIP"` | Service type (ClusterIP, NodePort, LoadBalancer) |
| tmpVolume.emptyDir | object | `{}` | emptyDir fields, for example `sizeLimit` or `medium` |
| tmpVolume.enabled | bool | `true` | Mount an emptyDir on `/tmp` in every container, initContainers included: the root filesystem is read-only |
