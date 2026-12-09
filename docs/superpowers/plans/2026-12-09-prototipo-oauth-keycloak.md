# Prototipo con OAuth de Keycloak — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Servidor MCP en Go que valida el access token de Keycloak, publica la metadata RFC 9728 y expone `estado_cuenta` y `probar_confirmacion`, con imagen distroless, Helm chart y guía de Keycloak (etapa 1, LABSMW-180).

**Architecture:** Un binario con dos listeners. El listener público sirve `/mcp` (Streamable HTTP del SDK, detrás de `auth.RequireBearerToken` y de un middleware de autorización que devuelve `403`) y `/.well-known/oauth-protected-resource`. El listener interno sirve `/healthz`, `/readyz` y `/metrics`. El verificador valida el JWT en forma local con el JWKS del realm.

**Tech Stack:** Go 1.27.5, `github.com/modelcontextprotocol/go-sdk` v1.9.1, `github.com/coreos/go-oidc/v3` (sólo `RemoteKeySet`/`StaticKeySet`), `github.com/go-jose/go-jose/v4`, `github.com/prometheus/client_golang`, Helm 4.2.3.

**Spec:** `docs/superpowers/specs/2026-12-04-multica-mcp-design.md` (§2 a §4, §8, §10, §11). Relevamiento: `docs/api-mapping.md`.

## Global Constraints

- Issuer: `https://idp.mikroways.net/auth/realms/mikroways`. JWKS por defecto: `<issuer>/protocol/openid-connect/certs`.
- Audiencia requerida: `multica-mcp`. El client ID permitido (`azp`) es distinto de `multica-mcp`. Valor por defecto: `multica-mcp-claude`.
- Algoritmos permitidos por defecto: `RS256`. Nunca `none` ni `HS*` (el config rechaza `HS*`).
- Tolerancia de reloj: 30 s.
- Grupo obligatorio: `multica-mcp-users` (acepta `multica-mcp-users` y `/multica-mcp-users`).
- `TokenInfo.UserID` = `iss + "|" + sub`.
- Fallas de firma, `alg`, `iss`, `exp`, `typ`, `aud`, `azp` → `401` con `WWW-Authenticate` que incluye `resource_metadata`. Falta de `email`/`email_verified` o de grupo → `403`.
- Logs: JSON con `log/slog`. Campos permitidos: `sub`, herramienta, resultado, código HTTP, duración, método y ruta sin query. Nunca headers, cuerpos, tokens, emails ni argumentos de herramientas.
- Textos para el usuario en español, cortos. Código y claves en inglés.
- Imagen distroless, usuario no root. El Ingress publica sólo `/mcp` y `/.well-known/oauth-protected-resource`.

## Review Focus

1. Un token con un `kid` desconocido (Keycloak rotó la clave) → el `RemoteKeySet` vuelve a leer el JWKS; el usuario no ve un `500`. Test: firma inválida devuelve `401`, nunca `500` (Task 3).
2. `aud` como string o como lista → los dos formatos se aceptan. Test en Task 3.
3. `email_verified` como string `"true"` (mapper mal configurado) → se rechaza con `403`; sólo vale el booleano `true`. Test en Task 4.
4. Un `panic` dentro de un handler con el token en el valor del panic → `500` y el log no contiene el token. Test en Task 6.
5. El cliente no declara elicitación → `probar_confirmacion` responde un texto claro, no un error. Test en Task 5.

---

### Task 1: Base del repo

**Files:**
- Create: `go.mod`, `.tool-versions`, `.gitignore`, `LICENSE`, `docs/superpowers/specs/2026-12-04-multica-mcp-design.md`, `docs/api-mapping.md`

- [ ] **Step 1:** `go mod init github.com/Mikroways/multica-mcp`. `.tool-versions` con `golang 1.27.5` y `helm 4.2.3`.
- [ ] **Step 2:** `LICENSE` con el texto completo de Apache 2.0. Copiar el diseño v2 y el relevamiento a las rutas indicadas.
- [ ] **Step 3:** Commit `chore: base del repo, licencia y documentos de diseño`.

### Task 2: Logger con redacción

**Files:**
- Create: `internal/logging/logging.go`, `internal/logging/logging_test.go`

**Interfaces:**
- Produces: `func New(w io.Writer, level slog.Level) *slog.Logger` (JSON). `func Redact(s string) string`.

- [ ] **Step 1: Test** `TestRedactsTokenShapedValues`: un log con `slog.String("x", "eyJhbGciOi.abc.def")`, `slog.String("y", "mul_abcdef")`, `slog.String("z", "Bearer abc")` y un `error` con `eyJ...` en el texto → la salida no contiene `eyJ`, `mul_` ni `Bearer abc`, y contiene `[REDACTED]`.
- [ ] **Step 2:** Correr `go test ./internal/logging/` → FAIL (no compila).
- [ ] **Step 3:** Implementar. `ReplaceAttr` redacta todo valor string (y `error`, y grupos) que contiene `eyJ`, `mul_`, `mat_` o `Bearer ` (sin distinguir mayúsculas). Es defensa en profundidad: el código igual no loguea valores sensibles.
- [ ] **Step 4:** `go test ./internal/logging/` → PASS. Commit.

### Task 3: Verificador del access token (pasos 1 a 6, 9 y 10 de §4.1)

**Files:**
- Create: `internal/oauth/verifier.go`, `internal/oauth/identity.go`, `internal/oauth/verifier_test.go`, `internal/oauth/testtoken_test.go`

**Interfaces:**
- Produces:
  - `type KeySet interface { VerifySignature(ctx context.Context, jwt string) ([]byte, error) }` (lo cumple `*oidc.RemoteKeySet`).
  - `type Config struct { Issuer string; Audience string; AllowedAZP []string; AllowedAlgs []string; ClockSkew time.Duration }`
  - `func NewVerifier(cfg Config, keys KeySet) (*Verifier, error)`
  - `func (v *Verifier) Verify(ctx context.Context, token string, r *http.Request) (*auth.TokenInfo, error)` — firma de `auth.TokenVerifier`.
  - `type Identity struct { Issuer, Subject, Email, Name string; EmailVerified bool; Groups []string }`
  - `func IdentityFromTokenInfo(ti *auth.TokenInfo) (Identity, bool)` — lee `ti.Extra["identity"]`.
  - `func UserID(iss, sub string) string` → `iss + "|" + sub`.

- [ ] **Step 1: Tests.** Helper de test que firma tokens RS256 con una clave generada y arma un `oidc.StaticKeySet`. Token base válido: `iss`, `sub`, `aud: ["multica-mcp","account"]`, `azp: "multica-mcp-claude"`, `typ: "Bearer"`, `exp` en 5 min, `email`, `email_verified: true`, `groups`, `name`. Tests de rechazo, cada uno con `errors.Is(err, auth.ErrInvalidToken)`:
  - `TestRejectsIDToken` (`typ: "ID"`);
  - `TestRejectsOtherAudience` (`aud: "otro-client"`);
  - `TestRejectsAZPNotAllowed` (`azp: "otro-client"`);
  - `TestRejectsAlgNotAllowed` (token `HS256` y token `RS512` con la misma clave);
  - `TestRejectsExpired` (`exp` hace 31 s) y `TestAcceptsWithinClockSkew` (`exp` hace 10 s);
  - `TestRejectsWrongIssuer`, `TestRejectsBadSignature` (firmado con otra clave), `TestRejectsMalformed`;
  - `TestRejectsMissingSub`.
  - `TestAcceptsValidToken`: `UserID == iss+"|"+sub`, `Expiration` = `exp`, identidad completa; `aud` como string también pasa.
  - `TestErrorsDoNotContainToken`: para cada rechazo, `err.Error()` no contiene el token ni `eyJ`.
- [ ] **Step 2:** `go test ./internal/oauth/` → FAIL.
- [ ] **Step 3:** Implementar. Orden: `jose.ParseSigned(token, allowedAlgs)` (rechaza `alg`), `keys.VerifySignature`, `json.Unmarshal` de los claims, `iss`, `exp`/`nbf` con skew, `typ == "Bearer"`, `aud` contiene `Audience`, `azp` en la lista, `sub` no vacío. Los mensajes de error son fijos (`"invalid token: <motivo>"`), nunca incluyen el token ni el error interno de JOSE. `NewVerifier` rechaza `none` y `HS*` en `AllowedAlgs`, `Audience` vacío, `AllowedAZP` vacío o con `Audience` adentro.
- [ ] **Step 4:** `go test ./internal/oauth/` → PASS. Commit.

### Task 4: Autorización (pasos 7 y 8 de §4.1, `403`)

**Files:**
- Create: `internal/oauth/authorize.go`, `internal/oauth/authorize_test.go`

**Interfaces:**
- Consumes: `IdentityFromTokenInfo`.
- Produces: `func RequireAuthorized(requiredGroup string, onReject func(r *http.Request, reason string)) func(http.Handler) http.Handler`. Razones: `email_not_verified`, `missing_group`, `no_identity`.

- [ ] **Step 1: Tests** (request con `auth.TokenInfo` en el contexto vía `auth.RequireBearerToken` y un verificador falso):
  - `TestForbiddenWithoutEmailVerified` → `403`, cuerpo "Tu email no está verificado en Keycloak." ;
  - `TestForbiddenWithEmailVerifiedAsString` (`"true"` string) → `403`;
  - `TestForbiddenWithoutEmail` → `403`;
  - `TestForbiddenWithoutGroup` → `403`, cuerpo "No estás en el grupo multica-mcp-users.";
  - `TestForbiddenWithSubgroupPath` (`/otro/multica-mcp-users`) → `403`;
  - `TestAllowsGroupWithLeadingSlash` y `TestAllowsGroupPlain` → `200`.
- [ ] **Step 2:** FAIL. **Step 3:** Implementar. El claim `email_verified` se decodifica como `any` en Task 3 y sólo `bool(true)` vale. **Step 4:** PASS. Commit.

### Task 5: Herramientas `estado_cuenta` y `probar_confirmacion`

**Files:**
- Create: `internal/tools/tools.go`, `internal/tools/tools_test.go`

**Interfaces:**
- Consumes: `oauth.IdentityFromTokenInfo`.
- Produces: `func Register(s *mcp.Server)`; `func NewServer(version string) *mcp.Server` (crea el server y registra las herramientas). Salidas:
  - `type AccountStatus struct { Name string \`json:"nombre"\`; Linked bool \`json:"vinculada"\`; Elicitation bool \`json:"soporta_elicitacion"\` }`
  - `type ConfirmationTest struct { Elicitation bool \`json:"soporta_elicitacion"\`; Action string \`json:"accion"\`; Confirmed bool \`json:"confirmo"\` }`

- [ ] **Step 1: Tests** (server real detrás de `auth.RequireBearerToken` con un verificador falso, en `httptest`; cliente `mcp.NewClient` con `StreamableClientTransport`):
  - `TestEstadoCuenta`: texto contiene "Ana Pérez", "sin vincular" y "no soporta" (cliente sin `ElicitationHandler`); `vinculada=false`; anotación `ReadOnlyHint=true`.
  - `TestEstadoCuentaWithElicitation`: cliente con `ElicitationHandler` → `soporta_elicitacion=true`, texto "soporta".
  - `TestProbarConfirmacionAccept`: handler devuelve `accept` con `{"confirmar": true}` → `accion="accept"`, `confirmo=true`, texto "confirmaste".
  - `TestProbarConfirmacionDecline` y `...Cancel` → `confirmo=false`.
  - `TestProbarConfirmacionAcceptWithFalse` (`accept` con `confirmar=false`) → `confirmo=false`.
  - `TestProbarConfirmacionWithoutElicitation` → no es error; texto "Tu cliente no soporta"; `accion="unsupported"`.
- [ ] **Step 2:** FAIL. **Step 3:** Implementar. El nombre sale de `name`, si no de `preferred_username`, si no "usuario". La elicitación pide un esquema con un booleano `confirmar`. Ningún argumento de herramienta. **Step 4:** PASS. Commit.

### Task 6: Servidor HTTP

**Files:**
- Create: `internal/httpserver/server.go`, `internal/httpserver/middleware.go`, `internal/httpserver/metrics.go`, `internal/httpserver/server_test.go`, `internal/httpserver/logs_test.go`

**Interfaces:**
- Consumes: `oauth.Verifier.Verify`, `oauth.RequireAuthorized`, `tools.NewServer`, `logging.New`.
- Produces:
  - `type Config struct { ResourceURL string; Issuer string; Scopes []string; RequiredGroup string; SessionTimeout time.Duration }`
  - `func NewPublic(cfg Config, verify auth.TokenVerifier, mcpServer *mcp.Server, log *slog.Logger, m *Metrics) http.Handler`
  - `func NewInternal(reg *prometheus.Registry) http.Handler`
  - `func NewMetrics(reg prometheus.Registerer) *Metrics`
  - `func ResourceMetadataURL(resourceURL string) string` → `<origen>/.well-known/oauth-protected-resource<path>` (RFC 9728 §3.1).

- [ ] **Step 1: Tests de comportamiento:**
  - `TestUnauthenticatedGets401WithResourceMetadata`: `POST /mcp` sin token → `401`; `WWW-Authenticate` contiene `resource_metadata="https://mcp.example/.well-known/oauth-protected-resource/mcp"`.
  - `TestProtectedResourceMetadata`: `GET /.well-known/oauth-protected-resource/mcp` y `GET /.well-known/oauth-protected-resource` → `200`, `resource`, `authorization_servers=[issuer]`, `scopes_supported=["openid","email","multica-mcp"]`, `bearer_methods_supported=["header"]`.
  - `TestRejectionsHTTP`: tabla con los 8 rechazos del criterio 1 contra `/mcp` (ID token, `aud`, `azp`, `alg`, vencido → `401`; sin `email_verified`, sin grupo → `403`).
  - `TestSessionOfOtherUser`: `initialize` con el token de A → `Mcp-Session-Id`; `tools/list` con el token de B y esa sesión → `403`.
  - `TestInternalNotOnPublic`: `GET /healthz` y `/metrics` en el handler público → `404`; en el interno → `200`.
  - `TestPanicIsRecovered`: handler que hace `panic(token)` → `500` sin el token en el cuerpo.
- [ ] **Step 2: Test de logs** `TestLogsNeverContainTokens` (en `logs_test.go`): un logger sobre un buffer. Recorre: sin token, token malformado, cada rechazo, sesión ajena, `estado_cuenta` y `probar_confirmacion` válidos, y el panic con el token. Afirma que el buffer no contiene el token exacto de prueba, `eyJ`, `Bearer` ni el email de prueba, y que sí contiene líneas de log (el test no pasa con un logger mudo).
- [ ] **Step 3:** FAIL. **Step 4:** Implementar. Cadena de `/mcp`: recover → access log → `auth.RequireBearerToken(verify, {ResourceMetadataURL, ClockSkew: 30s})` → `RequireAuthorized` → `mcp.NewStreamableHTTPHandler` (`Logger: nil`, `SessionTimeout`). Access log: `method`, `path` (sin query), `status`, `duration_ms`, `sub` (si hay `TokenInfo`). Middleware de recepción del MCP: loguea `tool` y `result` (`ok`/`error`) para `tools/call` y suma `multica_mcp_tool_calls_total{tool,result}`. `multica_mcp_auth_rejections_total{reason}` para `403`. `readyz`/`healthz` devuelven `ok`. **Step 5:** PASS. Commit.

### Task 7: Configuración y `main`

**Files:**
- Create: `internal/config/config.go`, `internal/config/config_test.go`, `cmd/multica-mcp/main.go`

**Interfaces:**
- Produces: `func Load(getenv func(string) string) (Config, error)`. Variables: `MCP_RESOURCE_URL` (obligatoria, `https://` salvo `MCP_ALLOW_INSECURE=true`), `OIDC_ISSUER` (por defecto el issuer de Mikroways), `OIDC_JWKS_URL`, `OIDC_AUDIENCE` (`multica-mcp`), `OIDC_ALLOWED_AZP` (`multica-mcp-claude`, separado por comas), `OIDC_ALLOWED_ALGS` (`RS256`), `OIDC_REQUIRED_GROUP` (`multica-mcp-users`), `LISTEN_ADDR` (`:8080`), `INTERNAL_LISTEN_ADDR` (`:9090`), `LOG_LEVEL` (`info`), `MCP_SESSION_TIMEOUT` (`30m`).

- [ ] **Step 1: Tests:** defaults; falta `MCP_RESOURCE_URL` → error; `http://` sin `MCP_ALLOW_INSECURE` → error; `OIDC_ALLOWED_ALGS=HS256` → error; `OIDC_ALLOWED_AZP=multica-mcp` → error.
- [ ] **Step 2:** FAIL. **Step 3:** Implementar `Load` y `main` (dos `http.Server` con timeouts, `ErrorLog` del logger, apagado con `SIGTERM`). `main` también acepta `-version`. **Step 4:** PASS, `go vet ./...`. Commit.

### Task 8: Imagen y Helm chart

**Files:**
- Create: `Dockerfile`, `.dockerignore`, `charts/multica-mcp/{Chart.yaml,values.yaml,templates/_helpers.tpl,templates/deployment.yaml,templates/service.yaml,templates/ingress.yaml,templates/serviceaccount.yaml,templates/servicemonitor.yaml,templates/NOTES.txt}`

- [ ] **Step 1:** Dockerfile multi-stage: `golang:1.27.5` con `CGO_ENABLED=0 -trimpath -ldflags "-s -w"`, final `gcr.io/distroless/static-debian12:nonroot`, `USER 65532:65532`, `EXPOSE 8080 9090`.
- [ ] **Step 2:** Chart: `securityContext` no root, `readOnlyRootFilesystem`, `drop: [ALL]`, `seccompProfile: RuntimeDefault`, `automountServiceAccountToken: false`. Service con puertos `http` (8080) e `internal` (9090). Ingress con dos paths `Prefix`: `/mcp` y `/.well-known/oauth-protected-resource`, sólo al puerto `http`. Probes al puerto `internal`. ServiceMonitor opcional (`metrics.serviceMonitor.enabled`). `replicaCount: 1` (las sesiones MCP viven en memoria; está dicho en `values.yaml`).
- [ ] **Step 3: Verificar:** `docker build -t multica-mcp:dev .` → OK; `docker run --rm multica-mcp:dev -version` → versión. `helm lint charts/multica-mcp` → 0 errores. `helm template t charts/multica-mcp --set config.resourceURL=https://x/mcp --set ingress.enabled=true --set ingress.host=x` → el Ingress sólo tiene los dos paths y ninguno va al puerto 9090.
- [ ] **Step 4:** Commit.

### Task 9: Guía de Keycloak y README

**Files:**
- Create: `docs/keycloak.md`. Modify: `README.md`.

- [ ] **Step 1:** `docs/keycloak.md` en español, STE100, un paso por acción, para el realm `mikroways`: grupo `multica-mcp-users`; client scope `multica-mcp` (mappers Audience `multica-mcp`, `email`, `email_verified`, Group Membership `groups` sin path completo; sólo en access token donde aplica); client público `multica-mcp-claude` (PKCE `S256`, redirect URI exactos de Claude, sin direct access grants, sin implicit, sin service account, full scope apagado, access token 5 min, sin `offline_access`, sesión del client fija, scope `multica-mcp` como default del client y no del realm); verificación con un token de prueba (qué claims revisar); qué hacer si Claude no encuentra la metadata del IdP. Marcar como inferido lo que no se verificó.
- [ ] **Step 2:** README: qué hace la etapa 1, cómo correrlo en local, variables, cómo correr los tests.
- [ ] **Step 3:** Commit.

### Task 10: Verificación final y PR

- [ ] `go test ./...`, `go vet ./...`, `docker build`, `helm lint`, `helm template` → todos OK.
- [ ] Push al fork, PR a `Mikroways/multica-mcp` desde `feat/prototipo-oauth-keycloak`, descripción en español con el checklist de la prueba manual con Claude.
