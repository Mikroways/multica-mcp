## Multica MCP

Servidor MCP remoto para gestionar workspaces de Multica desde Claude (web, desktop, móvil y voz). Cada usuario opera con su propia identidad. La autorización usa OAuth con Keycloak como servidor de autorización.

Licencia: Apache 2.0 (`LICENSE`).

### Estado: etapa 2 (vinculación)

- MCP sobre Streamable HTTP en `/mcp`.
- Metadata del recurso protegido (RFC 9728) en `/.well-known/oauth-protected-resource/mcp` y en `/.well-known/oauth-protected-resource`.
- Validación local del access token de Keycloak: firma (`RS256`), `iss`, `exp`, `typ`, `aud`, `azp` y `email_verified`. El JWKS se lee con un contexto propio y se vuelve a leer cada 10 minutos como máximo.
- Vinculación única con Multica: login por código al email del token de Keycloak. El MCP guarda el PAT de Multica cifrado (AES-256-GCM) y asociado al `sub` de Keycloak. Nunca guarda el email ni el JWT de Multica.
- Herramientas:
  - `estado_cuenta`: dice quién sos, si tu cuenta de Multica está vinculada y si tu cliente soporta confirmaciones.
  - `probar_confirmacion`: pide una confirmación (elicitación MCP) y dice qué contestaste. No cambia nada.
  - `vincular_cuenta`: manda un código a tu email.
  - `confirmar_codigo`: confirma el código y vincula la cuenta.
  - `desvincular_cuenta`: revoca el token en Multica y borra la vinculación.
  - `listar_workspaces`: lista tus workspaces de Multica.
- El resto de las herramientas llega en la etapa 3.

**Aviso:** el código de 6 números que decís o escribís queda en el historial de la conversación de Claude. Vale una sola vez y vence a los 10 minutos.

### Documentos

- Diseño: `docs/superpowers/specs/2026-12-04-multica-mcp-design.md`.
- Mapeo de la API de Multica: `docs/api-mapping.md`.
- Configuración de Keycloak y alta del conector en Claude: `docs/keycloak.md`.
- Despliegue, claves, rotación y procedimiento de incidente: `docs/deploy.md`.

### Endpoints

| Listener | Puerto | Rutas | Público |
|---|---|---|---|
| Público | `8080` | `/mcp`, `/.well-known/oauth-protected-resource[/mcp]` | Sí, por el Ingress |
| Interno | `9090` | `/healthz`, `/readyz`, `/metrics` | No |

### Configuración

| Variable | Default | Descripción |
|---|---|---|
| `MCP_RESOURCE_URL` | (obligatoria) | URL pública de `/mcp`. Usa `https`. |
| `OIDC_ISSUER` | `https://idp.mikroways.net/auth/realms/mikroways` | Issuer del realm. |
| `OIDC_JWKS_URL` | `<issuer>/protocol/openid-connect/certs` | JWKS del realm. |
| `OIDC_AUDIENCE` | `multica-mcp` | Valor que `aud` debe contener. |
| `OIDC_ALLOWED_AZP` | `multica-mcp-claude` | Client IDs permitidos, separados por coma. Distintos de la audiencia. |
| `OIDC_ALLOWED_ALGS` | `RS256` | Algoritmos de firma permitidos. No acepta `none` ni `HS*`. |
| `MCP_SCOPES_SUPPORTED` | `openid,email,multica-mcp` | `scopes_supported` de la metadata. |
| `LISTEN_ADDR` | `:8080` | Listener público. |
| `INTERNAL_LISTEN_ADDR` | `:9090` | Listener interno. |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` o `error`. |
| `MCP_SESSION_TIMEOUT` | `30m` | Tiempo máximo de una sesión MCP sin uso. |
| `MULTICA_API_URL` | (obligatoria) | URL de la API de Multica. Usa `https`. |
| `MCP_KEYS_DIR` | `/etc/multica-mcp/keys` | Directorio con `encryption_keys`, `confirmation_hmac_key` y `email_hmac_key`. |
| `STORE_DRIVER` | `postgres` | `postgres` (variables `PG*` de libpq) o `sqlite` (sólo desarrollo). |
| `PGHOST`, `PGPORT`, `PGDATABASE`, `PGUSER`, `PGPASSWORD` | | Conexión a Postgres. |
| `PGSSLMODE` | (obligatoria con `postgres`) | Debe ser `verify-full`. |
| `PGSSLROOTCERT` | | Bundle de CA de RDS. |
| `SQLITE_PATH` | | Archivo de SQLite, con `STORE_DRIVER=sqlite`. |
| `MCP_ALLOW_INSECURE` | `false` | Permite `http://` y otro `PGSSLMODE`. Sólo para pruebas locales. |

### Logs

Los logs son JSON. Tienen el método, la ruta del servidor (no la URL del request), el código HTTP, la duración, el `sub` de Keycloak, la herramienta, el resultado y, en la vinculación, un motivo fijo (por ejemplo `no_workspaces`). Nunca tienen headers, cuerpos, tokens, JWT o PAT de Multica, ids de PAT, códigos, emails ni argumentos de herramientas. Dos tests (`internal/httpserver/logs_test.go`) lo verifican, también en los caminos de error.

### Desarrollo

Las versiones de las herramientas están en `.tool-versions` (`asdf install`).

```bash
go test ./...
go vet ./...
go build -o bin/multica-mcp ./cmd/multica-mcp
```

Subcomandos: `multica-mcp` (servidor), `multica-mcp rekey` (re-cifra con la clave activa) y `multica-mcp cleanup` (borra vinculaciones inválidas o sin uso y revoca sus PATs).

Tests del store contra Postgres (variables `PG*` de una base de prueba):

```bash
go test -tags postgres ./internal/store/
```

Test de contrato de la vinculación contra Multica `v0.14.3` (imágenes fijadas por digest, código de desarrollo generado en cada corrida; necesita Docker Compose):

```bash
./test/contract/run.sh
```

### Imagen

```bash
docker build --build-arg VERSION=0.2.0 -t multica-mcp:0.2.0 .
```

La imagen es distroless y corre con el usuario `65532`.

Las versiones publicadas están en `ghcr.io/mikroways/multica-mcp` y el chart en `oci://ghcr.io/mikroways/charts/multica-mcp`. Sólo un tag `v*` publica: ver `docs/deploy.md` §7.

### Helm

```bash
helm lint charts/multica-mcp \
  --set config.resourceURL=https://multica-mcp.example/mcp \
  --set keys.existingSecret=multica-mcp-keys \
  --set database.dbOperator.create=true --set database.dbOperator.instance=rds \
  --set database.tls.caConfigMap=rds-ca
```

El detalle de los valores (claves, db-operator, TLS, CronJob y NetworkPolicy) está en `docs/deploy.md`.

El Ingress publica sólo `/mcp` y `/.well-known/oauth-protected-resource`. Las sesiones MCP viven en memoria: el chart usa una réplica.
