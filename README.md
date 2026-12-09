## Multica MCP

Servidor MCP remoto para gestionar workspaces de Multica desde Claude (web, desktop, móvil y voz). Cada usuario opera con su propia identidad. La autorización usa OAuth con Keycloak como servidor de autorización.

Licencia: Apache 2.0 (`LICENSE`).

### Estado: etapa 1 (prototipo)

- MCP sobre Streamable HTTP en `/mcp`.
- Metadata del recurso protegido (RFC 9728) en `/.well-known/oauth-protected-resource/mcp` y en `/.well-known/oauth-protected-resource`.
- Validación local del access token de Keycloak: firma (`RS256`), `iss`, `exp`, `typ`, `aud`, `azp` y `email_verified`.
- Herramientas:
  - `estado_cuenta`: dice quién sos, que la cuenta de Multica está sin vincular y si tu cliente soporta confirmaciones.
  - `probar_confirmacion`: pide una confirmación (elicitación MCP) y dice qué contestaste. No cambia nada.
- La vinculación con Multica y el resto de las herramientas llegan en las etapas 2 y 3.

### Documentos

- Diseño: `docs/superpowers/specs/2026-12-04-multica-mcp-design.md`.
- Mapeo de la API de Multica: `docs/api-mapping.md`.
- Configuración de Keycloak y alta del conector en Claude: `docs/keycloak.md`.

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
| `MCP_ALLOW_INSECURE` | `false` | Permite `http://`. Sólo para pruebas locales. |

### Logs

Los logs son JSON. Tienen el método, la ruta del servidor (no la URL del request), el código HTTP, la duración, el `sub` de Keycloak, la herramienta y el resultado. Nunca tienen headers, cuerpos, tokens, emails ni argumentos de herramientas. Un test (`internal/httpserver/logs_test.go`) lo verifica, también en los caminos de error.

### Desarrollo

Las versiones de las herramientas están en `.tool-versions` (`asdf install`).

```bash
go test ./...
go vet ./...
go build -o bin/multica-mcp ./cmd/multica-mcp
MCP_RESOURCE_URL=https://multica-mcp.example/mcp ./bin/multica-mcp
```

### Imagen

```bash
docker build --build-arg VERSION=0.1.0 -t multica-mcp:0.1.0 .
```

La imagen es distroless y corre con el usuario `65532`.

### Helm

```bash
helm lint charts/multica-mcp --set config.resourceURL=https://multica-mcp.example/mcp
helm template multica-mcp charts/multica-mcp \
  --set config.resourceURL=https://multica-mcp.example/mcp \
  --set ingress.enabled=true --set ingress.host=multica-mcp.example
```

El Ingress publica sólo `/mcp` y `/.well-known/oauth-protected-resource`. Las sesiones MCP viven en memoria: el chart usa una réplica.
