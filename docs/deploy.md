# Despliegue de Multica MCP

Esta guía es para quien despliega el MCP con helmfile y SOPS en Kubernetes. Un agente no despliega: un humano aplica estos pasos.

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

5. Generá la clave HMAC de la confirmación (`confirmation_hmac_key`). La usa la etapa 3, pero el MCP la exige desde ahora:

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

Las sesiones MCP viven en memoria: el chart usa una réplica. Los límites locales de `send-code` (uno por usuario por minuto y cuatro por minuto en total) también son por réplica.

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

Un pod que todavía no tiene la clave nueva no invalida los vínculos. El usuario recibe "No puedo leer tu vinculación ahora. Probá en un rato." y el log tiene `"reason":"unknown_key"` con el `key_id`. Reiniciá el pod.

Si `rekey` termina con `"ok":false`, una fila no se pudo descifrar. No borres la clave vieja: revisá el log (tiene el `sub` de la fila).

## 6. Procedimiento de incidente (riesgo A1)

Usá este procedimiento si alguien pudo leer la base y las claves del MCP, o si se filtró una clave del realm de Keycloak.

1. Si se filtró una clave del realm: borrala en Keycloak, creá otra y **reiniciá el MCP** (`kubectl rollout restart deployment/<release>-multica-mcp`). El MCP acepta una clave retirada hasta 10 minutos; el reinicio corta ese plazo.
2. Rotá las claves del MCP (sección 5) y borrá todas las filas de `account_links`.
3. Avisá a cada usuario vinculado: tiene que revisar su lista de tokens en Multica y revocar los que no reconoce. Un PAT robado puede crear otros PATs (riesgo A1).
4. Pedí al administrador de Multica la lista de PATs creados en la ventana del incidente.
5. Cada usuario vincula su cuenta otra vez con `vincular_cuenta`.
