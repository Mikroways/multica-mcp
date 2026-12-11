# Despliegue de Multica MCP

Esta guía es para quien despliega el MCP con helmfile y SOPS en Kubernetes.

**[I]** marca un dato inferido, que no se probó. Verificalo cuando apliques el paso.

## 1. Qué necesita el MCP

| Dependencia | Para qué |
|---|---|
| Keycloak (realm `mikroways`) | Valida el access token. Ver `docs/keycloak.md`. |
| API de Multica (`https://api-multica.mikroways.net`) | Las herramientas llaman a la API con el PAT de cada usuario. |
| Postgres externo (RDS) con db-operator | Guarda las vinculaciones cifradas (tabla `account_links`). El chart no trae un Postgres propio. |
| Tres claves propias | Cifran el PAT y calculan dos HMAC. Van en un Secret propio, separado de las credenciales de la base. |

No hay más secretos: el client de Keycloak es público (sin secret) y no hay token de servicio de Multica.

## 2. Generar las claves

Cada clave es un valor aleatorio de 32 bytes en base64. Las tres claves son distintas. El MCP no arranca si una clave HMAC es igual a otra clave.

1. Generá la clave de cifrado:

   ```bash
   openssl rand -base64 32
   ```

2. Elegí un `key_id` para esa clave. Usá sólo letras, números, `.`, `_` y `-`. Ejemplo: `2026-12`.
3. Armá el valor de `encryption_keys` con este JSON:

   ```json
   {"active":"2026-12","keys":{"2026-12":"<clave en base64>"}}
   ```

4. Generá la clave HMAC del email (`email_hmac_key`):

   ```bash
   openssl rand -base64 32
   ```

5. Generá la clave HMAC de la confirmación (`confirmation_hmac_key`). Firma los valores `confirmacion` de la confirmación firmada ([sección 3.9](#39-confirmación-antes-de-arrancar-agentes)). El MCP la exige aunque ese modo esté apagado:

   ```bash
   openssl rand -base64 32
   ```

6. Guardá los tres valores en el archivo de secretos del helmfile y cifralo con SOPS. Nunca los escribas en claro en git, en un issue ni en un log.

## 3. Valores del chart

El chart sale del starter `multiple-containers` de [mw-helm-starter](https://github.com/Mikroways/mw-helm-starter) (chart `0.3.0` o posterior). El servidor está en `containers.app` y el job de limpieza en `cronjobs.cleanup`. La configuración del servidor son variables de entorno en `containers.app.config.env`: los nombres están en el README, sección "Configuración". Para migrar desde el chart `0.2.0`, ver la [sección 8](#8-migrar-desde-el-chart-020).

Valores mínimos:

```yaml
containers:
  app:
    config:
      env:
        MCP_RESOURCE_URL: https://multica-mcp.mikroways.net/mcp
```

Además hacen falta las claves (§3.1), la base de datos (§3.2) y el CA de RDS (§3.3).

### 3.1 Claves

Opción A: el chart crea el Secret con los valores que descifra SOPS.

```yaml
keys:
  create: true
  encryptionKeys: '{"active":"2026-12","keys":{"2026-12":"<base64>"}}'
  confirmationHMACKey: <base64>
  emailHMACKey: <base64>
```

Opción B: un Secret que ya existe, con las claves `encryption_keys`, `confirmation_hmac_key` y `email_hmac_key`.

```yaml
keys:
  existingSecret: multica-mcp-keys
```

El Secret se monta como archivos en `/etc/multica-mcp/keys`, sólo lectura, en el servidor y en el job de limpieza (`extraVolumes` y `extraVolumeMounts`). Las claves nunca son variables de entorno. Con la opción A, un cambio de las claves reinicia el pod (anotación `checksum/keys`).

Los archivos tienen modo `0444`. El pod no fija `fsGroup`, así que los archivos son de `root:root`. La imagen corre con el usuario `65532`, que es el único usuario del contenedor. Con `0440` el servidor no puede leer las claves.

### 3.2 Base de datos (db-operator)

Opción A: el chart crea el recurso `Database` de db-operator en la `DbInstance` de RDS.

```yaml
database:
  dbOperator:
    create: true
    instance: <nombre-de-la-DbInstance>
    deletionProtected: true
```

db-operator crea un Secret y un ConfigMap llamados `<release>-multica-mcp-db-credentials`. El chart los lee.

Opción B: un Secret y un ConfigMap que ya existen, con el formato de db-operator.

```yaml
database:
  secretName: multica-mcp-db-credentials
  configMapName: multica-mcp-db-credentials
```

El chart lee estas claves (se cambian en `database.keys`):

| Origen | Clave | Variable del MCP |
|---|---|---|
| Secret | `POSTGRES_DB` | `PGDATABASE` |
| Secret | `POSTGRES_USER` | `PGUSER` |
| Secret | `POSTGRES_PASSWORD` | `PGPASSWORD` |
| ConfigMap | `DB_CONN` | `PGHOST` |
| ConfigMap | `DB_PORT` | `PGPORT` |

`database.host` y `database.port` reemplazan los valores del ConfigMap.

### 3.3 TLS a RDS

La conexión usa `sslmode=verify-full`: el MCP verifica el certificado de RDS y el nombre del host. El MCP no arranca con otro modo.

1. Descargá el bundle de CA de RDS:

   ```bash
   curl -fsSLo global-bundle.pem https://truststore.pki.rds.amazonaws.com/global/global-bundle.pem
   ```

2. Creá un ConfigMap con el bundle, en el namespace del MCP (o agregalo al helmfile):

   ```bash
   kubectl create configmap rds-ca --from-file=global-bundle.pem
   ```

3. Configurá el chart:

   ```yaml
   database:
     tls:
       caConfigMap: rds-ca
       caKey: global-bundle.pem
   ```

`DB_CONN` debe ser el nombre DNS de RDS (el que está en el certificado), no una IP.

### 3.4 Multica

```yaml
containers:
  app:
    config:
      env:
        MULTICA_API_URL: https://api-multica.mikroways.net
```

### 3.5 Job de limpieza

Un CronJob (`cleanup-<release>-multica-mcp`) corre `multica-mcp cleanup` todos los días (`cronjobs.cleanup.schedule`, por defecto `17 3 * * *`). Para pausarlo, usá `cronjobs.cleanup.suspend: true`. El job lee el mismo ConfigMap que el servidor (`app-<release>-multica-mcp`), la misma base y las mismas claves. El job:

1. Busca las vinculaciones inválidas y las que no se usan hace más de 90 días.
2. Revoca el PAT de cada una en Multica.
3. Borra la fila.

Si Multica no responde, la fila queda para la próxima corrida.

### 3.6 NetworkPolicy

`networkPolicy.enabled: true` crea una NetworkPolicy:

- Entrada al puerto `8080` sólo desde el namespace del ingress controller (`networkPolicy.ingressFrom`).
- Entrada al puerto `9090` sólo desde el namespace de monitoreo (`networkPolicy.metricsFrom`).
- Salida a DNS (`kube-system`, puerto 53) y a `networkPolicy.egress`. Por defecto, puertos `443` (Keycloak y Multica) y `5432` (RDS) a cualquier IP. Cambiá `0.0.0.0/0` por los CIDR de tu red cuando los sepas.

Antes de activarla, verificá que el CNI del cluster aplica NetworkPolicy, también la de salida.

### 3.7 Réplicas

Las sesiones MCP, el último workspace de cada usuario y los valores `confirmacion` viven en memoria: el chart usa una réplica. El chart falla con `autoscaling.enabled: true`.

Los límites locales también son por réplica:

| Llamada a Multica | Por usuario | En total | Límite de Multica (por IP) |
|---|---|---|---|
| `send-code` (`vincular_cuenta`) | 1 cada 60 s | 4 por minuto | 5 por minuto |
| `verify-code` (`confirmar_codigo`) | 3 por minuto | 15 por minuto | 20 por minuto |

Todas las réplicas salen por la misma IP. Con más de una réplica, el límite en total deja de valer: N réplicas permiten N veces ese límite y pueden pasar el límite de Multica.

### 3.8 Ingress (ingress-nginx)

Publicá sólo dos rutas: `/mcp` (`Exact`) y `/.well-known/oauth-protected-resource` (`Prefix`, incluye `/.well-known/oauth-protected-resource/mcp`). El Ingress va siempre al puerto `8080`. `/healthz`, `/readyz` y `/metrics` quedan dentro del cluster, en el puerto `9090`.

`ingress.hosts` es una lista. Una lista de los values reemplaza la lista por defecto entera: escribí las dos rutas con el host. `--set ingress.hosts[0].host=...` borra las rutas. El chart falla si un host no tiene host o rutas.

El MCP se publica sólo con TLS. Con `ingress.enabled: true`, cada host de `ingress.hosts` tiene que estar en `ingress.tls`. Si no está, el chart falla.

```yaml
containers:
  app:
    config:
      env:
        # Tiene que ser el host del Ingress, terminado en /mcp.
        MCP_RESOURCE_URL: https://multica-mcp.mikroways.net/mcp

ingress:
  enabled: true
  className: nginx
  hosts:
    - host: multica-mcp.mikroways.net
      paths:
        - path: /mcp
          pathType: Exact
        - path: /.well-known/oauth-protected-resource
          pathType: Prefix
  annotations:
    # Cada confirmación espera la respuesta del usuario hasta 2 minutos.
    nginx.ingress.kubernetes.io/proxy-read-timeout: "180"
    nginx.ingress.kubernetes.io/proxy-send-timeout: "180"
    # Streamable HTTP manda la respuesta como stream (SSE). Sin buffer, cada
    # mensaje llega a Claude en el momento.
    nginx.ingress.kubernetes.io/proxy-buffering: "off"
    # Opcional, si el cluster usa cert-manager:
    # cert-manager.io/cluster-issuer: <issuer>
  tls:
    - secretName: multica-mcp-tls
      hosts:
        - multica-mcp.mikroways.net
```

Por qué los timeouts:

1. `probar_confirmacion` y cada confirmación antes de arrancar un agente esperan la respuesta del usuario hasta 2 minutos (`internal/tools/tools.go:32`, `internal/tools/gate.go:146`). Mientras espera, el stream no manda datos.
2. ingress-nginx corta una conexión sin datos a los 60 s por defecto (`proxy-read-timeout`). El valor `180` deja margen sobre los 2 minutos.
3. El MCP no tiene un timeout de escritura propio (`cmd/multica-mcp/main.go:147-151`). El límite lo pone el Ingress.

Si el cluster usa otro controller de Ingress, aplicá el mismo criterio: timeout de lectura y escritura mayor que 120 s y sin buffer de respuesta.

### 3.9 Confirmación antes de arrancar agentes

```yaml
containers:
  app:
    config:
      env:
        MCP_CONFIRMATION_FALLBACK: "off"
```

Con `off` (por defecto), un cliente de Claude sin elicitación no puede arrancar agentes.

Con `signed`, el MCP usa una confirmación firmada de un solo uso, con la clave `confirmation_hmac_key`. El modelo puede confirmar sin el usuario. No pongas `signed` sin una decisión escrita de quien es responsable del proyecto.

El detalle y el riesgo están en [docs/operations.md, sección 4](operations.md#4-confirmación-antes-de-arrancar-agentes).

## 4. Verificar el despliegue

1. `kubectl get pods`: el pod está `Ready`. `/readyz` responde `200` sólo cuando el JWKS de Keycloak está cargado y Postgres responde.
2. En los logs, buscá `"msg":"server started"`.
3. Desde Claude, corré `estado_cuenta` y después `vincular_cuenta`.

Si el despliegue falla, volvé a la versión anterior ([sección 9](#9-volver-a-una-versión-anterior-rollback)).

## 5. Rotar la clave de cifrado

1. Generá una clave nueva con `openssl rand -base64 32` y elegí un `key_id` nuevo.
2. Agregá la clave nueva a `encryption_keys` y marcala como activa. Dejá la clave vieja en la lista:

   ```json
   {"active":"2027-06","keys":{"2026-12":"<vieja>","2027-06":"<nueva>"}}
   ```

3. Desplegá. El MCP cifra con la clave nueva y re-cifra cada fila vieja cuando la lee.
   - Si el chart crea el Secret (`keys.create: true`), la anotación `checksum/keys` reinicia el pod.
   - Si usás `keys.existingSecret`, el pod no se reinicia solo. Reinicialo antes del paso 4: `kubectl rollout restart deployment/<release>-multica-mcp`.
4. Corré `rekey` una vez, con la misma configuración que el Deployment. Ejemplo con el CronJob (el comando no se probó en un cluster):

   ```bash
   kubectl create job --from=cronjob/cleanup-<release>-multica-mcp rekey-manual \
     --dry-run=client -o yaml | sed 's/- cleanup/- rekey/' | kubectl apply -f -
   ```

5. En el log del job, verificá `"msg":"rekey finished"` con `"ok":true`.
6. Borrá la clave vieja de `encryption_keys` y desplegá otra vez.

Un pod que todavía no tiene la clave nueva no invalida ni borra los vínculos. Esto vale también para `desvincular_cuenta` y para el job de limpieza: la fila queda, para revocar el PAT cuando el pod tenga la clave. El usuario recibe "No puedo leer tu vinculación ahora. Probá en un rato." y el log tiene `"reason":"unknown_key"` con el `key_id`. Reiniciá el pod.

Esto vale también para `confirmar_codigo`: si la fila anterior usa una clave que el pod no tiene, el MCP revoca el PAT nuevo y no cambia la fila. El usuario recibe "No pude vincular tu cuenta. Probá en un rato." y el log tiene `"msg":"link rejected"` y `"reason":"key_unavailable"` con el `key_id`.

Si `rekey` termina con `"ok":false`, una fila no se pudo descifrar. No borres la clave vieja: revisá el log (tiene el `sub` de la fila).

### 5.1 Cambiar `email_hmac_key`

`email_hmac_key` no tiene rotación: el MCP guarda el HMAC del email con una sola clave. Cambiala sólo si se filtró.

Si cambiás `email_hmac_key`:

1. Todas las vinculaciones pasan a inválidas. En el próximo uso, el HMAC del email del token no coincide con el HMAC guardado. El log tiene `"reason":"email_changed"`.
2. Cada usuario recibe "Tu vinculación venció. Decí 'vincular cuenta'." y vincula de nuevo.
3. Al vincular de nuevo, el MCP revoca el PAT anterior en Multica.
4. El job de limpieza borra las vinculaciones inválidas que nadie vinculó de nuevo, y revoca su PAT.

Antes del cambio, avisá a los usuarios que tienen que vincular su cuenta de nuevo.

## 6. Procedimiento de incidente

El procedimiento está en [docs/operations.md, sección 3](operations.md#3-procedimiento-de-incidente), junto con la operación diaria del MCP.

## 7. Publicar una versión

El workflow `.github/workflows/build-and-publish.yml` hace esto:

| Evento | Qué hace |
|---|---|
| Pull request a `main` | Corre `gofmt`, `go vet`, `go test -race`, `hadolint`, `helm lint`, `helm template`, `helm unittest` y los tests de contrato contra Multica `v0.14.3`. Construye la imagen, la analiza con `trivy` (falla con una vulnerabilidad `HIGH` o `CRITICAL` que tiene arreglo) y empaqueta el chart. **No publica nada.** |
| Tag `v*` en `Mikroways/multica-mcp` | Corre los mismos tests, incluidos los de contrato. Publica la imagen y el chart con la versión del tag. |

Sólo un tag publica. Crear el tag es la confirmación humana de la publicación. Un tag en un fork no publica nada. Un tag sobre un commit que no está en `main` tampoco: el job falla antes de publicar.

### 7.1 Crear el tag

1. Mergeá a `main` todo lo que va en la versión.
2. Creá el tag sobre `main`. El formato es `v<MAJOR>.<MINOR>.<PATCH>`, con un sufijo opcional (`v0.3.0-rc.1`). Con otro formato, el workflow falla y no publica.

   ```bash
   git switch main && git pull
   git tag -a v0.2.0 -m "v0.2.0"
   git push origin v0.2.0
   ```

   También se puede crear desde **Releases > Draft a new release** en GitHub.
3. En **Actions**, verificá que el job **Publish image and chart** termina bien.

Qué publica el tag `v0.2.0`:

| Artefacto | Referencia |
|---|---|
| Imagen | `ghcr.io/mikroways/multica-mcp:0.2.0` |
| Chart (OCI) | `oci://ghcr.io/mikroways/charts/multica-mcp`, versión `0.2.0` |

- La imagen tiene sólo el tag de la versión. No hay tag `latest` ni `0.2`: un tag publicado no cambia.
- El chart se publica con `version` y `appVersion` iguales a la versión del tag, aunque `Chart.yaml` diga otra cosa. Así el chart usa por defecto la imagen de la misma versión.
- La imagen es sólo `linux/amd64`.
- No borres ni vuelvas a crear un tag publicado. Para corregir algo, publicá una versión nueva.

### 7.2 Visibilidad del paquete

La primera publicación crea dos paquetes en la organización: `multica-mcp` (imagen) y `charts/multica-mcp` (chart). GHCR los crea privados **[I]**. Elegí una de estas opciones.

Opción A (recomendada): hacer públicos los paquetes. El repo es público y la imagen no tiene secretos.

1. En GitHub, abrí la organización **Mikroways > Packages > multica-mcp**.
2. Abrí **Package settings**.
3. En **Danger Zone**, elegí **Change visibility** y después **Public**.
4. Hacé lo mismo con el paquete `charts/multica-mcp`.

Si GitHub no ofrece **Public**, la organización no permite paquetes públicos. Un Owner lo cambia en **Organization settings > Packages**. Los textos de pantalla son **[I]**.

Opción B: dejar los paquetes privados y usar credenciales.

1. Creá un token clásico de GitHub con el permiso `read:packages`, de una cuenta con acceso de lectura a los dos paquetes. GHCR no acepta tokens fine-grained **[I]**.
2. Para la imagen, creá un Secret `kubernetes.io/dockerconfigjson` en el namespace del MCP, con el token cifrado con SOPS. Ejemplo sin cifrar (no lo guardes así en git):

   ```yaml
   apiVersion: v1
   kind: Secret
   metadata:
     name: ghcr-pull
   type: kubernetes.io/dockerconfigjson
   stringData:
     .dockerconfigjson: '{"auths":{"ghcr.io":{"auth":"<base64 de usuario:token>"}}}'
   ```

3. Configurá el chart. El Deployment y el CronJob usan el Secret:

   ```yaml
   imagePullSecrets:
     - name: ghcr-pull
   ```

4. Para el chart, helmfile también necesita el token (ver §7.3).

Si un push posterior del workflow falla con `403`, el repo perdió acceso de escritura al paquete. En **Package settings > Manage Actions access**, agregá el repo `multica-mcp` con el rol **Write** **[I]**.

### 7.3 Ejemplo de helmfile con el chart OCI

```yaml
# helmfile.yaml
repositories:
  - name: mikroways-charts
    url: ghcr.io/mikroways/charts
    oci: true
    # Sólo con paquetes privados (§7.2, opción B):
    # username: '{{ requiredEnv "GHCR_USER" }}'
    # password: '{{ requiredEnv "GHCR_TOKEN" }}'

releases:
  - name: multica-mcp
    namespace: multica-mcp
    chart: mikroways-charts/multica-mcp
    version: 0.2.0
    values:
      - values/multica-mcp.yaml        # config, database, ingress (§3)
    secrets:
      - secrets/multica-mcp.sops.yaml  # keys (§2 y §3.1), cifrado con SOPS
```

- `values/multica-mcp.yaml` tiene `containers.app.config.env`, `database` e `ingress` (§3.2 a §3.8). Los valores de Keycloak están en `docs/keycloak.md` §9.
- `secrets/multica-mcp.sops.yaml` tiene el bloque `keys` con `create: true` (§3.1). helmfile lo descifra con el plugin helm-secrets.
- Fijá siempre `version`. Para actualizar, cambiá `version` y aplicá con `helmfile diff` y `helmfile apply`.

## 8. Migrar desde el chart `0.2.0`

El chart `0.3.0` sale del starter `multiple-containers` de mw-helm-starter. Cambian las claves de `values.yaml`. El chart no acepta las claves viejas: una clave vieja no tiene efecto.

### 8.1 Tabla de claves

| Clave en `0.2.0` | Clave en `0.3.0` |
|---|---|
| `replicaCount`, `nameOverride`, `fullnameOverride` | Sin cambio |
| `config.resourceURL` | `containers.app.config.env.MCP_RESOURCE_URL`. Tiene que empezar con `https://`: si no, el chart falla. |
| `config.oidc.issuer` | `containers.app.config.env.OIDC_ISSUER` |
| `config.oidc.jwksURL` | `containers.app.config.env.OIDC_JWKS_URL` |
| `config.oidc.audience` | `containers.app.config.env.OIDC_AUDIENCE` |
| `config.oidc.allowedAZP` (lista) | `containers.app.config.env.OIDC_ALLOWED_AZP` (texto, separado por comas) |
| `config.oidc.allowedAlgs` (lista) | `containers.app.config.env.OIDC_ALLOWED_ALGS` (texto, separado por comas) |
| `config.scopesSupported` (lista) | `containers.app.config.env.MCP_SCOPES_SUPPORTED` (texto, separado por comas) |
| `config.logLevel` | `containers.app.config.env.LOG_LEVEL` |
| `config.sessionTimeout` | `containers.app.config.env.MCP_SESSION_TIMEOUT` |
| `multica.apiURL` | `containers.app.config.env.MULTICA_API_URL` |
| `confirmation.fallback` (agregada en `main` por el PR #8, sin release) | `containers.app.config.env.MCP_CONFIRMATION_FALLBACK`. Valores: `off` (por defecto) o `signed` (§3.9). |
| `image.repository`, `image.tag`, `image.pullPolicy` | Sin cambio |
| `resources` | `containers.app.resources` |
| `securityContext` | `containerSecurityContext` |
| `podSecurityContext.runAsUser`, `runAsGroup`, `fsGroup` | Se quitan. La imagen define el usuario (`USER 65532:65532`). |
| `podLabels` | Se quita. El starter no la tiene. |
| `serviceAccount.create`, `name`, `annotations` | Sin cambio |
| `service.type` | Sin cambio |
| `service.port` | `service.ports[0].port` y `service.servicePort` |
| `service.internalPort` | `service.ports[1].port` |
| `ingress.enabled`, `ingress.className`, `ingress.annotations` | Sin cambio |
| `ingress.host` | `ingress.hosts[0].host`. Cada host lleva las dos rutas (§3.8): sin rutas, el chart falla. |
| `ingress.tls.enabled`, `ingress.tls.secretName` | `ingress.tls` (lista con `secretName` y `hosts`). En `0.2.0` el TLS estaba activo por defecto, con el Secret `<release>-multica-mcp-tls`. En `0.3.0` la lista está vacía por defecto: escribila. Con `ingress.enabled: true`, el chart falla sin una entrada con `secretName` para cada host. Para conservar el certificado de `0.2.0`, usá `secretName: <release>-multica-mcp-tls`. |
| `cleanup.enabled: false` | `cronjobs.cleanup.suspend: true` |
| `cleanup.schedule` | `cronjobs.cleanup.schedule` |
| `cleanup.resources` | `cronjobs.cleanup.containers.cleanup.resources` |
| No existía | `cronjobs.cleanup.activeDeadlineSeconds` (por defecto `1800`): duración máxima de cada Job de limpieza. |
| `keys.*` | Sin cambio |
| `database.*` | Sin cambio |
| `networkPolicy.*` | Sin cambio |
| `metrics.serviceMonitor.*` | Sin cambio |
| `imagePullSecrets`, `nodeSelector`, `tolerations`, `affinity`, `podAnnotations` | Sin cambio |

### 8.2 Nombres de objetos

| Objeto | `0.2.0` | `0.3.0` |
|---|---|---|
| Deployment | `<release>-multica-mcp` | Sin cambio |
| Contenedor del servidor | `multica-mcp` | `app` |
| CronJob | `<release>-multica-mcp-cleanup` | `cleanup-<release>-multica-mcp` |
| ConfigMap de la configuración | No existía (variables en el Deployment) | `app-<release>-multica-mcp` |
| Secret de claves (`keys.create: true`) | `<release>-multica-mcp-keys` | Sin cambio |
| `Database` de db-operator y su Secret | `<release>-multica-mcp-db`, `<release>-multica-mcp-db-credentials` | Sin cambio |

El `Database` de db-operator conserva el nombre: la actualización no crea otra base.

### 8.3 Pasos

Prepará todo antes del paso 4: desde ese paso el MCP no tiene pods.

1. Cambiá los values del release con la tabla de §8.1. Con el Ingress activo, escribí `ingress.hosts` con las dos rutas e `ingress.tls` con un `secretName` para cada host (§3.8).
2. Corré `helmfile diff`. Tiene que terminar sin errores: un values inválido hace fallar el render, por ejemplo sin `ingress.tls`.
3. En la salida del diff, verificá que el `Database` de db-operator y el Secret de claves no se borran.
4. Borrá el Deployment. El selector del Deployment agrega la label `app.kubernetes.io/component`, y Kubernetes no permite cambiar el selector de un Deployment:

   ```bash
   kubectl delete deployment <release>-multica-mcp -n <namespace>
   ```

   El MCP queda sin pods hasta el paso 5. Las sesiones MCP viven en memoria y se pierden, igual que en cualquier reinicio del pod. Las vinculaciones están en Postgres y no se pierden.
5. Aplicá con `helmfile apply`. helmfile crea el Deployment nuevo **[I]**.
6. Verificá el despliegue (§4).

Estos pasos no se probaron en un cluster. Los marcados con **[I]** son inferidos.

## 9. Volver a una versión anterior (rollback)

La versión del chart fija también la versión de la imagen (`appVersion`, §7.1). Volver a un chart anterior vuelve también a la imagen anterior.

### 9.0 Antes de volver atrás: migraciones de la base

El servidor aplica las migraciones de la base al arrancar y nunca las deshace. Una versión anterior no aplica las migraciones que no conoce, pero tampoco borra las columnas o tablas que agregó la versión nueva.

1. Abrí `internal/store/migrations.go` en el tag de la versión nueva (por ejemplo, `v0.3.1`) y en el tag de la versión anterior.
2. Compará el `version` más alto de la lista `migrations` en los dos tags.
3. Si es el mismo número, seguí con §9.1 o §9.2.
4. Si la versión nueva tiene una migración más, elegí una opción:
   - No vuelvas atrás. Corregí el problema con una versión nueva.
   - Restaurá el backup de la base de antes de la actualización y después volvé atrás. Se pierden las vinculaciones creadas o cambiadas después del backup: esos usuarios vinculan su cuenta otra vez.

Hasta `0.3.0` hay una sola migración (`version: 1`).

### 9.1 Entre versiones con las mismas claves (por ejemplo, de `0.3.1` a `0.3.0`)

Con helmfile (GitOps, el camino normal):

1. En el helmfile, volvé `version` del release a la versión anterior. Si cambiaste los values en la misma versión, volvé también ese cambio en git.
2. Compará con `helmfile diff`.
3. Aplicá con `helmfile apply`.
4. Verificá el despliegue (§4).

Con Helm, en una emergencia:

1. Buscá la revisión anterior:

   ```bash
   helm history <release> -n <namespace>
   ```

   Si la revisión no aparece (Helm guarda un número limitado de revisiones), usá la opción con helmfile.
2. Volvé a esa revisión. Helm usa el chart y los values de esa revisión:

   ```bash
   helm rollback <release> <revisión> -n <namespace>
   ```

3. Verificá el despliegue (§4).
4. Volvé `version` en el helmfile a la misma versión. Si no lo hacés, el próximo `helmfile apply` instala otra vez la versión nueva.

### 9.2 De `0.3.0` a `0.2.0`

El chart `0.2.0` tiene otro selector en el Deployment: no tiene la label `app.kubernetes.io/component`. Kubernetes no permite cambiar el selector de un Deployment. Por eso hay que borrar el Deployment antes de volver atrás, igual que en la migración (§8.3).

Prepará todo antes del paso 3: desde ese paso el MCP no tiene pods.

1. Elegí cómo volver a `0.2.0`:
   - Helm: corré `helm history <release> -n <namespace>` y anotá el número de la revisión de `0.2.0`. Si no aparece, usá helmfile.
   - helmfile: poné `version: 0.2.0` y volvé los values a las claves de `0.2.0` (la tabla de §8.1, de derecha a izquierda). Lo más simple es revertir en git el commit de la migración.
2. Con helmfile, corré `helmfile diff`. Tiene que terminar sin errores.
3. Borrá el Deployment:

   ```bash
   kubectl delete deployment <release>-multica-mcp -n <namespace>
   ```

   El MCP queda sin pods hasta el paso 4. Las sesiones MCP se pierden. Las vinculaciones están en Postgres y no se pierden.
4. Aplicá la opción del paso 1. Helm o helmfile crean el Deployment de `0.2.0` **[I]**.
   - Helm: `helm rollback <release> <revisión de 0.2.0> -n <namespace>`. Helm usa los values de esa revisión, con las claves de `0.2.0`.
   - helmfile: `helmfile apply`.
5. Verificá el despliegue (§4).

Qué cambia al volver a `0.2.0` **[I]**:

- Helm borra el ConfigMap `app-<release>-multica-mcp` y el CronJob `cleanup-<release>-multica-mcp`, y crea el CronJob `<release>-multica-mcp-cleanup`.
- El `Database` de db-operator y el Secret de claves tienen el mismo nombre en las dos versiones. Helm no los borra.
- `0.2.0` monta las claves con modo `0440` y `fsGroup: 65532`.

Si te olvidás del paso 3, `helm rollback` o `helmfile apply` fallan con un error de campo inmutable (`field is immutable`) en el selector del Deployment **[I]**. Borrá el Deployment y repetí el paso 4.

Estos pasos no se probaron en un cluster. Los marcados con **[I]** son inferidos.
