# Despliegue de Multica MCP

Esta guía es para quien despliega el MCP con helmfile y SOPS en Kubernetes.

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

El Secret se monta como archivos en `/etc/multica-mcp/keys`, sólo lectura. Con la opción A, un cambio de las claves reinicia el pod (anotación `checksum/keys`).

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
multica:
  apiURL: https://api-multica.mikroways.net
```

### 3.5 Job de limpieza

Un CronJob corre `multica-mcp cleanup` todos los días (`cleanup.schedule`, por defecto `17 3 * * *`). El job:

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

Las sesiones MCP, el último workspace de cada usuario y los valores `confirmacion` viven en memoria: el chart usa una réplica.

Los límites locales también son por réplica:

| Llamada a Multica | Por usuario | En total | Límite de Multica (por IP) |
|---|---|---|---|
| `send-code` (`vincular_cuenta`) | 1 cada 60 s | 4 por minuto | 5 por minuto |
| `verify-code` (`confirmar_codigo`) | 3 por minuto | 15 por minuto | 20 por minuto |

Todas las réplicas salen por la misma IP. Con más de una réplica, el límite en total deja de valer: N réplicas permiten N veces ese límite y pueden pasar el límite de Multica.

### 3.8 Ingress (ingress-nginx)

El Ingress del chart publica sólo dos rutas: `/mcp` (`Exact`) y `/.well-known/oauth-protected-resource` (`Prefix`, incluye `/.well-known/oauth-protected-resource/mcp`). `/healthz`, `/readyz` y `/metrics` quedan dentro del cluster, en el puerto `9090`.

```yaml
config:
  # Tiene que ser el host del Ingress, terminado en /mcp.
  resourceURL: https://multica-mcp.mikroways.net/mcp

ingress:
  enabled: true
  className: nginx
  host: multica-mcp.mikroways.net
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
    enabled: true
    # Por defecto: <release>-multica-mcp-tls
    secretName: ""
```

Por qué los timeouts:

1. `probar_confirmacion` y cada confirmación antes de arrancar un agente esperan la respuesta del usuario hasta 2 minutos (`internal/tools/tools.go:32`, `internal/tools/gate.go:146`). Mientras espera, el stream no manda datos.
2. ingress-nginx corta una conexión sin datos a los 60 s por defecto (`proxy-read-timeout`). El valor `180` deja margen sobre los 2 minutos.
3. El MCP no tiene un timeout de escritura propio (`cmd/multica-mcp/main.go:147-151`). El límite lo pone el Ingress.

Si el cluster usa otro controller de Ingress, aplicá el mismo criterio: timeout de lectura y escritura mayor que 120 s y sin buffer de respuesta.

Claude llama al MCP desde las [IP de salida de Anthropic](https://platform.claude.com/docs/en/api/ip-addresses#outbound-ip-addresses) (`160.79.104.0/21` y `153.61.208.0/20`). Si el Ingress o un WAF limita las IP de origen, permití esas IP. Esas IP las comparten todos los clientes de Anthropic: no reemplazan la validación del token.

### 3.9 Confirmación antes de arrancar agentes

```yaml
confirmation:
  fallback: "off"
```

Con `off` (por defecto), un cliente de Claude sin elicitación no puede arrancar agentes.

Con `signed`, el MCP usa una confirmación firmada de un solo uso, con la clave `confirmation_hmac_key`. El modelo puede confirmar sin el usuario. No pongas `signed` sin una decisión escrita de quien es responsable del proyecto.

El detalle y el riesgo están en [docs/operations.md, sección 4](operations.md#4-confirmación-antes-de-arrancar-agentes).

## 4. Verificar el despliegue

1. `kubectl get pods`: el pod está `Ready`. `/readyz` responde `200` sólo cuando el JWKS de Keycloak está cargado y Postgres responde.
2. En los logs, buscá `"msg":"server started"`.
3. Desde Claude, corré `estado_cuenta` y después `vincular_cuenta`.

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
   kubectl create job --from=cronjob/<release>-multica-mcp-cleanup rekey-manual \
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
| Pull request a `main` | Corre `gofmt`, `go vet`, `go test -race`, `helm lint`, `helm template` y los tests de contrato contra Multica `v0.14.3`. Construye la imagen y empaqueta el chart. **No publica nada.** |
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

La primera publicación crea dos paquetes en la organización: `multica-mcp` (imagen) y `charts/multica-mcp` (chart). Si GHCR los crea privados, elegí una de estas opciones.

Opción A (recomendada): hacer públicos los paquetes. El repo es público y la imagen no tiene secretos.

1. En GitHub, abrí la organización **Mikroways > Packages > multica-mcp**.
2. Abrí **Package settings**.
3. En **Danger Zone**, elegí **Change visibility** y después **Public**.
4. Hacé lo mismo con el paquete `charts/multica-mcp`.

Si GitHub no ofrece **Public**, la organización no permite paquetes públicos. Un Owner lo cambia en **Organization settings** > **Packages**.

Opción B: dejar los paquetes privados y usar credenciales.

1. Creá un token clásico de GitHub con el permiso `read:packages`, de una cuenta con acceso de lectura a los dos paquetes. Usá un token clásico: no uses un token fine-grained.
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

Si un push posterior del workflow falla con `403`, el repo perdió acceso de escritura al paquete. En **Package settings > Manage Actions access**, agregá el repo `multica-mcp` con el rol **Write**.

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

- `values/multica-mcp.yaml` tiene `config`, `multica`, `database` e `ingress` (§3.2 a §3.8). Los valores de Keycloak están en `docs/keycloak.md` §9.
- `secrets/multica-mcp.sops.yaml` tiene el bloque `keys` con `create: true` (§3.1). helmfile lo descifra con el plugin helm-secrets.
- Fijá siempre `version`. Para actualizar, cambiá `version` y aplicá con `helmfile diff` y `helmfile apply`.
