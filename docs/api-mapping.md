---
title: Mapeo de la API de Multica para el servidor MCP
version-multica: 0.14.0 (commit 3d2dbf62ad2030b0617ce0db2ba1d88496f94e69, 2026-12-02)
estado: relevamiento de LABSMW-178, validado contra v0.14.3 en las etapas 2 (§10) y 3 (§11)
---

## 1. Alcance y fuentes

- Versión relevada: Multica `0.14.0`, commit `3d2dbf62ad2030b0617ce0db2ba1d88496f94e69` (tag `v0.14.0`). Es la misma versión que el CLI del runtime (`multica 0.14.0 (commit: 3d2dbf62a)`).
- Fuente: repo `github.com/multica-ai/multica` en ese commit. El repo tiene el CLI (`server/cmd/multica/`) y también el servidor (`server/cmd/server/`, `server/internal/`). Por eso leí los dos lados: qué envía el CLI y qué acepta y responde el servidor.
- Todas las referencias `archivo:línea` son relativas a `server/` en ese commit.
- Leyenda:
  - **[V-código]** verificado leyendo el código (con archivo y línea).
  - **[V-run]** verificado en ejecución contra `https://api-multica.mikroways.net` con tokens falsos (no usé mi token ni códigos reales).
  - **[I]** inferido. Hay que confirmarlo.

## 2. Convenciones comunes de la API

### 2.1 Autenticación

- Header: `Authorization: Bearer <token>` **[V-código]** `internal/cli/client.go:228-230`, `internal/middleware/auth.go:265-278`.
- El middleware acepta tres tipos de token por prefijo **[V-código]** `internal/middleware/auth.go:125,166,219`:

| Prefijo | Tipo | Uso para el MCP |
|---|---|---|
| `mul_` | Personal Access Token (PAT), opaco, guardado como hash | **Sí** (recomendado, ver §4) |
| (sin prefijo, JWT HS256) | Sesión de usuario, emitida por `verify-code` | Sólo para crear el PAT |
| `mat_` | Token de tarea de agente | No |

- También acepta la cookie `multica_auth` (navegador, con CSRF). El MCP no la usa **[V-código]** `internal/middleware/auth.go:108-112`.

### 2.2 Workspace

- Las rutas de workspace exigen un workspace. El CLI envía `X-Workspace-ID: <uuid>` **[V-código]** `internal/cli/client.go:231-233`.
- El servidor también acepta `X-Workspace-Slug`, `?workspace_slug=` y `?workspace_id=` **[V-código]** `internal/middleware/workspace.go:110-155`.
- Sin workspace: `400 {"error":"workspace_id or workspace_slug is required"}` **[V-código]** `internal/middleware/workspace.go:208-210`.
- Usuario que no es miembro del workspace: `404 {"error":"workspace not found"}` (no 403) **[V-código]** `internal/middleware/workspace.go:243-249`.

### 2.3 Formato de error

- Handlers: `{"error": "<mensaje>"}` y a veces `"code"` **[V-código]** `internal/handler/handler.go:644-654`.
- Middleware de auth: `http.Error` con cuerpo JSON pero `Content-Type: text/plain; charset=utf-8` **[V-código]** `internal/middleware/auth.go:104,183,226`. El cliente debe parsear el cuerpo por código HTTP, no por `Content-Type`.

### 2.4 Headers opcionales del CLI

- `X-Client-Capabilities`, `X-Client-Platform`, `X-Client-Version`, `X-Client-OS` **[V-código]** `internal/cli/client.go:226-261`. No son obligatorios **[I]**. Propuesta: enviar `X-Client-Platform: multica-mcp` y la versión, para trazabilidad.

## 3. Flujo de login por código (email)

### 3.1 Pasos

1. `POST /auth/send-code` — sin auth.
   - Body: `{"email": "<email>"}`.
   - `200 {"message":"Verification code sent"}`.
   - **[V-código]** ruta `cmd/server/router.go:1743`, handler `internal/handler/auth.go:357-460`, request `internal/handler/auth.go:139-141`.
2. El usuario recibe un código de 6 dígitos por email **[V-código]** `internal/handler/auth.go:148-155`.
3. `POST /auth/verify-code` — sin auth.
   - Body: `{"email": "<email>", "code": "<6 dígitos>"}`.
   - `200 {"token": "<JWT>", "user": {...}}`. También setea cookies (el MCP las ignora).
   - **[V-código]** ruta `cmd/server/router.go:1744`, handler `internal/handler/auth.go:462-594`, respuesta `internal/handler/auth.go:134-137`.
4. Con ese JWT, crear un PAT: `POST /api/tokens` (ver §4).

Nota: el CLI **no** usa el login por código. El CLI abre el navegador, recibe un JWT por callback local y lo cambia por un PAT de 90 días (`POST /api/tokens`) **[V-código]** `cmd/multica/cmd_auth.go:256-385`. El flujo por código es el de la web. El MCP debe llamar a `send-code`/`verify-code` en forma directa.

### 3.2 Reglas y límites del código

| Regla | Valor | Referencia |
|---|---|---|
| Vencimiento del código | 10 minutos | `internal/handler/auth.go:442` **[V-código]** |
| Un código nuevo por email | cada 60 s, si no: `429 {"error":"please wait before requesting another code"}` | `internal/handler/auth.go:420-423` **[V-código]** |
| Sólo el último código vale | los anteriores se invalidan | `internal/handler/auth.go:431-435` **[V-código]** |
| Intentos por código | 5 | `pkg/db/queries/verification_code.sql:34` **[V-código]** |
| Bloqueo por email | 10 fallos → 15 min, `429` con `Retry-After` | `internal/handler/auth.go:58-59,492-500` **[V-código]** |
| Código inválido o vencido | `400 {"error":"invalid or expired code"}` | `internal/handler/auth.go:510,529,539` **[V-código]** |
| Rate limit por IP, `send-code` | 5/min (`RATE_LIMIT_AUTH`) | `cmd/server/router.go:1739` **[V-código]** |
| Rate limit por IP, `verify-code` | 20/min (`RATE_LIMIT_AUTH_VERIFY`) | `cmd/server/router.go:1740` **[V-código]** |

**Impacto en el diseño:** el rate limit es por IP de origen. Todos los usuarios del MCP salen por la misma IP. Entonces el límite es de 5 `send-code` por minuto **para todo el conector** **[V-código + I]**. El servidor sólo confía en `X-Forwarded-For` de proxies listados en `RATE_LIMIT_TRUSTED_PROXIES` `cmd/server/router.go:1720`. Para el uso esperado (vinculación una sola vez por usuario) alcanza **[I]**. El MCP debe mostrar un mensaje claro ante `429`.

### 3.3 Alta de usuarios nuevos

- Si el email no existe en Multica, `send-code` y `verify-code` **crean el usuario** cuando el servidor permite el alta (`ALLOW_SIGNUP`, allowlists o invitación pendiente) **[V-código]** `internal/handler/auth.go:383-395` (`send-code`), `:237` (`findOrCreateUser`), `:305` (`checkSignupAllowed`).
- Si el alta no está permitida: `403` con el mensaje de alta **[V-código]** `internal/handler/auth.go:387-391`.
- **Impacto en el diseño:** el criterio "un usuario sin cuenta en Multica no puede operar" no está garantizado por la API. Depende de la configuración del servidor de Multica **[I]**. Propuesta: después de vincular, llamar `GET /api/workspaces`. Si la lista está vacía, rechazar la vinculación y revocar el PAT.

### 3.4 Token que devuelve `verify-code`

- Tipo: JWT firmado con HS256 y un secreto del servidor **[V-código]** `internal/handler/auth.go:222-230`.
- Claims: `sub` (UUID del usuario), `email`, `name`, `sid`, `exp`, `iat` **[V-código]** `internal/handler/auth.go:222-229`.
- Vencimiento: `AUTH_TOKEN_TTL`, por defecto **30 días** **[V-código]** `internal/auth/cookie.go:47,119-143`.
- Renovación: `POST /api/auth/refresh` extiende la sesión deslizante **[V-código]** `internal/handler/session.go:49-120`.
- Revocación: **no hay revocación individual**. `POST /auth/logout` sólo borra cookies **[V-código]** `internal/handler/auth.go:907-910`. El JWT sólo deja de valer por `exp`, por cambio del secreto o si el usuario queda deshabilitado **[V-código + I]**.

## 4. Token personal de larga duración (PAT)

**Resultado: sí. Con el JWT de `verify-code` se puede crear un PAT por API.** **[V-código]**

- `POST /api/tokens` — auth: `Bearer <JWT>`. Sin workspace.
  - Body: `{"name": "<texto>", "expires_in_days": <int opcional>}`.
  - Si `expires_in_days` falta o es `<= 0`, **el PAT no vence**.
  - `201` con `{"id","name","token_prefix","expires_at","last_used_at","created_at","token"}`. `token` es `mul_` + 40 hex y se muestra **una sola vez**.
  - Sólo actores humanos (JWT o PAT). Un token de agente (`mat_`) recibe `403`.
  - **[V-código]** ruta `cmd/server/router.go:2254-2260`, handler `internal/handler/personal_access_token.go:55-119`, formato `internal/auth/jwt.go:61-67`. Uso en el CLI: `cmd/multica/cmd_auth.go:350-356`.
- `GET /api/tokens` — lista los PAT del usuario (sin el secreto) **[V-código]** `internal/handler/personal_access_token.go:121-139`.
- `DELETE /api/tokens/{id}` — revoca. `204` también si el id no existe (idempotente). Invalida la cache **[V-código]** `internal/handler/personal_access_token.go:261-289`.
- `POST /api/tokens/current/renew` — extiende `expires_at` a +90 días cuando quedan menos de 7 días. No cambia el secreto **[V-código]** `internal/handler/personal_access_token.go:16-28,165-259`.
- Validación en cada request: el PAT vale si `revoked = FALSE` y (`expires_at` nulo o futuro) **[V-código]** `pkg/db/queries/personal_access_token.sql:6-10`. Cache de 10 min, limitada al vencimiento del PAT **[V-código]** `internal/auth/pat_cache.go:19`, `internal/middleware/auth.go:199-206`.

**Consecuencias para la vinculación (para el diseño):**

1. El MCP guarda el PAT (`mul_...`), no el JWT. El PAT es revocable por el usuario desde Multica y por el MCP. El JWT no es revocable.
2. El MCP guarda también el `id` del PAT. Con el `id` puede revocarlo al desvincular.
3. El JWT se usa una sola vez (crear el PAT) y se descarta. No se guarda.
4. Decisión pendiente: PAT sin vencimiento o con vencimiento (por ejemplo 90 días) y renovación con `/api/tokens/current/renew`. Esto lo decide el diseño.
5. Nombre sugerido para el PAT: `Multica MCP (<cliente>)`, para que el usuario lo reconozca en su lista de tokens **[I]**.

## 5. Respuesta ante un token vencido o revocado

| Caso | HTTP | Cuerpo | Evidencia |
|---|---|---|---|
| PAT inexistente, revocado o vencido | 401 | `{"error":"invalid token"}` | **[V-run]** con un PAT falso. **[V-código]** `internal/middleware/auth.go:186-190` y SQL §4 |
| JWT vencido o con firma inválida | 401 | `{"error":"invalid token"}` | **[V-run]** con un JWT falso. **[V-código]** `internal/middleware/auth.go:218-227` |
| JWT sin `sub` | 401 | `{"error":"invalid claims"}` | **[V-código]** `internal/middleware/auth.go:230-241` |
| Sin header de auth | 401 | `{"error":"missing authorization"}` | **[V-código]** `internal/middleware/auth.go:102-105` |
| Usuario borrado (token aún válido) en `/api/me` | 401 | `{"error":"user not found"}` | **[V-código]** `internal/handler/auth.go:603-607` |
| PAT revocado entre cache y DB en `renew` | 401 | `{"error":"token is no longer valid"}` | **[V-código]** `internal/handler/personal_access_token.go:180-187` |
| Usuario deshabilitado o fuera de la allowlist | 403 | mensaje de acceso | **[V-código]** `internal/middleware/auth.go:24-51`, `internal/auth/access_allowlist.go:22` |

Salida del CLI en la prueba **[V-run]** (`--debug`, tokens falsos):

```text
[debug] http: GET /api/workspaces status=401 body={"error":"invalid token"}
```

**Regla propuesta para el MCP:** cualquier `401` de la API de Multica significa "credencial no válida". El MCP borra la vinculación y pide `vincular_cuenta` otra vez. Un vencido y un revocado no se distinguen por la respuesta **[V-código]**.

**Pendiente:** confirmar que el servidor desplegado en `api-multica.mikroways.net` es la versión `0.14.0`. La prueba con tokens falsos coincide con el código, pero no prueba la versión **[I]**.

## 6. Endpoints por herramienta

Todas las rutas de §6.2 a §6.8 llevan `Authorization: Bearer <PAT>` y `X-Workspace-ID: <uuid>`, salvo que diga lo contrario. Las rutas están dentro del grupo `RequireWorkspaceMember` **[V-código]** `cmd/server/router.go:2328-2329`.

### 6.1 `vincular_cuenta` / `confirmar_codigo`

| Paso | Método y ruta | Auth | Workspace |
|---|---|---|---|
| `vincular_cuenta` | `POST /auth/send-code` | ninguna | no |
| `confirmar_codigo` (1) | `POST /auth/verify-code` | ninguna | no |
| `confirmar_codigo` (2) | `POST /api/tokens` | `Bearer <JWT>` | no |
| `confirmar_codigo` (3) | `GET /api/me` | `Bearer <PAT>` | no |
| `confirmar_codigo` (4) | `GET /api/workspaces` | `Bearer <PAT>` | no |

- Detalle en §3 y §4.
- `GET /api/me` devuelve `{"id","name","email","avatar_url","language","timezone",...}` **[V-código]** ruta `cmd/server/router.go:1908`, handler `internal/handler/auth.go:596-614`. El CLI lo usa para validar el PAT nuevo `cmd/multica/cmd_auth.go:358-366`.
- Control propuesto: el `email` de `/api/me` debe ser igual (sin distinguir mayúsculas) al `email` del token de Keycloak. Si no, revocar el PAT y rechazar **[I]**.
- El email que va a `send-code` sale del token de Keycloak, nunca de un parámetro (requisito del proyecto).

### 6.2 `listar_workspaces`

- `GET /api/workspaces` — sin `X-Workspace-ID`.
- Respuesta: array de `{"id","name","slug","description","issue_prefix","avatar_url","created_at","updated_at","pinned_at",...}`.
- Campos que usamos: `id`, `name`, `slug`, `issue_prefix`.
- **[V-código]** ruta `cmd/server/router.go:1963`, handler `internal/handler/workspace.go:193-232`, tipo `internal/handler/workspace.go:99-125`. CLI: `cmd/multica/cmd_workspace.go:226-239`.

### 6.3 `listar_issues`

- `GET /api/issues?<filtros>`.
- Parámetros que usamos:

| Parámetro | Valor | Nota |
|---|---|---|
| `status` / `statuses` | lista separada por coma de claves (`todo`, `in_progress`, ...) | `internal/handler/issue.go:1564-1566` |
| `status_categories` | lista de categorías | `internal/handler/issue.go:1572-1574` |
| `assignee_id` | UUID de miembro, agente o squad | `internal/handler/issue.go:1406` |
| `assignee_types` | `member`, `agent`, `squad` | `internal/handler/issue.go:1585-1590` |
| `project_id` | UUID | `internal/handler/issue.go:1442` |
| `open_only` | `true` = sólo abiertos, sin límite | `internal/handler/issue.go:1476-1477` |
| `limit` / `offset` | por defecto 100, máximo 100 | `internal/handler/issue.go:1548-1560` |
| `sort` / `direction` | por ejemplo `updated_at` + `desc` | `internal/handler/issue.go:1609` |

- Respuesta: `{"issues": [IssueResponse...], "total": <int>}` **[V-código]** `internal/handler/issue.go:1941-1945`.
- Campos de `IssueResponse` que usamos: `id`, `identifier` (por ejemplo `LABSMW-178`), `title`, `status`, `status_name`, `status_category`, `priority`, `assignee_type`, `assignee_id`, `project_id`, `updated_at` **[V-código]** `internal/handler/issue.go:41-101`.
- CLI: `cmd/multica/cmd_issue.go:864-1036` (petición en la línea 1033).
- Resolución de nombres para voz (el usuario dice "asignado a Juan", "proyecto X"):
  - Miembros: `GET /api/workspaces/{id}/members` → `[{"user_id","name","email","role",...}]` **[V-código]** `cmd/server/router.go:1971`, CLI `cmd/multica/cmd_issue.go:3979`.
  - Agentes: `GET /api/agents?workspace_id=<uuid>` → `[{"id","name","status","archived_at",...}]` **[V-código]** `cmd/server/router.go:2682`, `internal/handler/agent.go:1232`, CLI `cmd/multica/cmd_issue.go:3990`.
  - Squads: `GET /api/squads` **[V-código]** `cmd/server/router.go:2577`, CLI `cmd/multica/cmd_issue.go:4010`.
  - Proyectos: `GET /api/projects?workspace_id=<uuid>` → `{"projects":[...]}` **[V-código]** CLI `cmd/multica/cmd_id_resolver.go:400-412`.
  - El CLI hace la resolución nombre → id del lado del cliente `cmd/multica/cmd_issue.go:4182`. El MCP debe hacer lo mismo **[V-código]**.

### 6.4 `ver_issue`

- `GET /api/issues/{id}`. `{id}` acepta UUID **o** identificador (`LABSMW-178`) **[V-código]** `internal/handler/handler.go:1142-1172`.
- Respuesta: `IssueResponse` completo (incluye `description`, `description_revision`, `blocking`).
- Comentarios: `GET /api/issues/{id}/comments` → array de `{"id","author_type","author_id","content","parent_id","created_at","reply_count",...}`. Parámetros útiles: `roots_only`, `summary`, `recent`, `tail`, `since` **[V-código]** ruta `cmd/server/router.go:2379`, handler `internal/handler/comment.go:349-646`, tipo `internal/handler/comment.go:28-90`.
- CLI: `cmd/multica/cmd_issue.go:1376-1395` (issue) y `cmd/multica/cmd_issue.go:2831-2934` (comentarios).
- Para respuestas por voz, conviene `summary=true` y `recent=<n>` **[I]**.

### 6.5 `crear_issue`

- `POST /api/issues`.
- Body (campos que usamos): `{"title", "description", "status", "priority", "assignee_type", "assignee_id", "project_id", "parent_issue_id"}` **[V-código]** `internal/handler/issue.go:3213-3244`.
- `201` con `IssueResponse` (+ `pr_auto_complete_disabled`) **[V-código]** `internal/handler/issue.go:3782`.
- Errores relevantes:
  - `400 {"error":"title is required"}` `internal/handler/issue.go:3387`.
  - `409 {"code":"active_duplicate_issue","error":"...","issue":{...}}` si ya hay un issue activo igual. Se fuerza con `"allow_duplicate": true` `internal/handler/issue.go:3721-3731`.
  - `400` proyecto o padre inexistente `internal/handler/issue.go:3733-3738`.
- CLI: `cmd/multica/cmd_issue.go:1747-1935` (petición en la línea 1929).
- **Atención:** crear un issue con un agente o squad asignado **dispara una ejecución** (salvo estado `backlog`). Ver §7.

### 6.6 `comentar_issue`

- `POST /api/issues/{id}/comments`.
- Body: `{"content", "parent_id", "suppress_agent_ids"}` **[V-código]** `internal/handler/comment.go:1441-1455`.
- Header opcional `Idempotency-Key` para reintentos seguros **[V-código]** CLI `cmd/multica/cmd_issue.go:3109-3113`, servidor `internal/handler/comment.go:1950`.
- `201` con `CommentResponse` + `trigger_outcomes` **[V-código]** `internal/handler/comment.go:89,1990-1995`.
- CLI: `cmd/multica/cmd_issue.go:3002-3113`.
- **Atención:** un comentario puede **disparar agentes**: el agente asignado al issue, menciones `@agente`, el líder de un squad mencionado, el autor del hilo **[V-código]** `internal/handler/comment.go:1482-1488,1990`. Ver §7.

### 6.7 `asignar_agente`

- `PUT /api/issues/{id}`.
- Body: `{"assignee_type": "agent" | "squad" | "member", "assignee_id": "<uuid>"}`. Opcional `"suppress_run": true` para no disparar **[V-código]** `internal/handler/issue.go:3787-3826`.
- Respuesta: `IssueResponse` + `run_outcome` = `{"target_type","target_id","status","reason_code"}`, con `status` ∈ `queued | coalesced | deferred | blocked` **[V-código]** `internal/handler/issue.go:121-123,4569`, `internal/handler/issue_trigger.go:109-114`.
- CLI: `cmd/multica/cmd_issue.go:2352-2419` (petición en la línea 2403, `--no-start` → `suppress_run` en las líneas 2397-2399). Mensaje del resultado: `cmd/multica/cmd_issue_run_outcome.go:73`.

### 6.8 `ver_estado`

| Dato | Método y ruta | Respuesta | Referencia |
|---|---|---|---|
| Ejecuciones activas de un issue | `GET /api/issues/{id}/active-task` | `{"tasks":[AgentTaskResponse]}` | `cmd/server/router.go:2401`, `internal/handler/daemon.go:6532-6560` **[V-código]** |
| Historial de ejecuciones | `GET /api/issues/{id}/task-runs[?active=true]` | array de `AgentTaskResponse` | `cmd/server/router.go:2408`, `internal/handler/daemon.go:6668`, CLI `cmd/multica/cmd_issue.go:3327-3360` **[V-código]** |
| Agentes trabajando en el workspace | `GET /api/working-agents?type=issue[&project=<uuid>]` | `[{"id","name","avatar_url","running_task_count","issue_ids"}]` | `cmd/server/router.go:2832`, `internal/handler/agent.go:3352`, CLI `cmd/multica/cmd_project.go:1386` **[V-código]** |
| Progreso de sub-issues | `GET /api/issues/child-progress` | (no relevado en detalle) | `cmd/server/router.go:2350`, `internal/handler/issue.go:2784` **[V-código]** ruta; forma **[I]** |

- Campos de `AgentTaskResponse` que usamos: `id`, `agent_id`, `issue_id`, `issue_identifier`, `issue_title`, `status`, `started_at`, `completed_at`, `error`, `failure_reason` **[V-código]** `internal/handler/agent.go:401-460`.
- Valores de `status` de una tarea: `queued`, `dispatched`, `running`, `completed`, `failed`, `cancelled` **[I]** (no los verifiqué en el enum).

## 7. ¿`asignar_agente` dispara una ejecución?

**Sí.** **[V-código]**

- Asignar un issue a un agente o squad (cambio de asignado) encola una tarea para el agente (o para el líder del squad) **[V-código]** `internal/service/issue_trigger.go:115-175` (fuente `RunSourceAssign` en la línea 137), `internal/handler/issue.go:4462-4498,4569`.
- No dispara cuando:
  - el estado es `backlog` (estacionado) `internal/service/issue_trigger.go:163`;
  - el issue tiene bloqueantes abiertos `internal/service/issue_trigger.go:155`;
  - el issue está en triage `internal/service/issue_trigger.go:159`;
  - el body trae `"suppress_run": true` `internal/handler/issue.go:4498`;
  - el agente no está disponible o el usuario no puede invocarlo (`run_outcome.status = blocked`).
- Un runtime apagado **no** impide el encolado: la tarea corre cuando la máquina vuelve **[V-código]** `internal/service/issue.go:1032-1047`.
- Otras escrituras que también disparan agentes:
  - `crear_issue` con un agente o squad asignado **[V-código]** `internal/service/issue.go:642,959-998`.
  - `comentar_issue` en un issue asignado a un agente, o con menciones **[V-código]** `internal/handler/comment.go:1990`.
  - Cambiar el estado de `backlog` a uno activo **[V-código]** `internal/service/issue_trigger.go:139-141`.

**Vista previa sin efectos (para la confirmación explícita):**

- `POST /api/issues/preview-trigger` con `{"issue_ids":[...], "is_create": bool, "assignee_type", "assignee_id", "status", "project_id"}` → `{"triggers":[{"issue_id","agent_id","source"}], "total_count"}` **[V-código]** `cmd/server/router.go:2366`, `internal/handler/issue_trigger.go:269-330`.
- `POST /api/issues/{id}/comments/trigger-preview` con `{"content","parent_id"}` → `{"agents":[{"id","name","source","reason"}], "blocked":[...]}` **[V-código]** `cmd/server/router.go:2376`, `internal/handler/comment.go:1457-1476,1545`.
- Propuesta: el MCP llama a la vista previa antes de `asignar_agente`, `crear_issue` y `comentar_issue`. Si `total_count > 0` (o `agents` no está vacío), pide confirmación y dice qué agente va a arrancar **[I]**.

## 8. Otros hallazgos

- Multica tiene rutas `/api/apps/mcp` y OAuth de "apps" (`cmd/server/router.go:1795-1799`). Son para que los **agentes** de Multica usen MCP externos. No exponen Multica como servidor MCP para Claude **[V-código]** (lectura de rutas; no relevé el handler en detalle).
- Si el servidor de Multica no tiene SMTP ni Resend configurado, imprime el código en su stdout (`[DEV] Verification code for ...`) **[V-código]** `internal/service/email.go:375-378`. Es un riesgo de la instancia de Multica, no del MCP. Conviene confirmar que producción tiene email configurado.
- En entornos no productivos existe un código fijo de desarrollo (`isDevVerificationCode`) **[V-código]** `internal/handler/auth.go:157-168`. No aplica en producción.

## 9. Resumen: verificado e inferido

| Tema | Estado |
|---|---|
| Rutas, métodos, headers y bodies de §6 | V-código |
| Login por código: endpoints, límites, JWT 30 días, sin revocación | V-código |
| Crear PAT con el JWT, PAT sin vencimiento, revocación por `id` | V-código |
| 401 `{"error":"invalid token"}` para PAT y JWT inválidos | V-código + V-run |
| Asignar, crear o comentar dispara agentes; `suppress_run` y vista previa | V-código |
| Versión del servidor desplegado = 0.14.0 | **I**, falta confirmar |
| Rate limit de `send-code` compartido por todos los usuarios del MCP | V-código + I (depende de proxies) |
| `verify-code` puede crear usuarios nuevos | V-código; efecto real depende de `ALLOW_SIGNUP` en la instancia (**I**) |
| Valores del enum de estado de tareas | **I** |
| Forma de `GET /api/issues/child-progress` | **I** |

No hice ninguna escritura en Multica. No llamé a `send-code` ni a `verify-code` contra la instancia real, para no enviar códigos a usuarios.

## 10. Validación contra Multica `v0.14.3` (etapa 2)

Producción corre Multica `v0.14.3` (commit `5258ad93a`, verificado en `/health` en LABSMW-183). El test de contrato `internal/linking/contract_test.go` (`./test/contract/run.sh`) levanta esa versión con la imagen `ghcr.io/multica-ai/multica-backend:v0.14.3` fijada por digest y verifica **[V-run]**, el 2026-12-09:

| Endpoint | Resultado |
|---|---|
| `GET /health` | Devuelve el commit `5258ad93a`. |
| `POST /auth/send-code` y `POST /auth/verify-code` | Con el código de desarrollo (`APP_ENV=test`), `verify-code` devuelve un JWT. |
| `POST /api/tokens` con el JWT | `201` con `id`, `token` (`mul_...`) y `expires_at` a 90 días. |
| `GET /api/me` con el PAT | Devuelve el email del usuario. |
| `GET /api/workspaces` con el PAT | Lista vacía para un usuario nuevo; un elemento después de `POST /api/workspaces`. |
| `POST /api/tokens/current/renew` | Con 90 días por delante: `renewed = false` y el mismo `expires_at`. |
| `DELETE /api/tokens/{id}` con el JWT o con el mismo PAT | El PAT pasa a dar `401` en `GET /api/me` (sin esperar el cache de 10 min). |
| Límite de `send-code` por email | Un segundo código para el mismo email necesita esperar 60 s. |

La lectura del código de `v0.14.3` (`server/internal/handler/auth.go`, `personal_access_token.go`) coincide con §3 y §4 para estos endpoints.

## 11. Validación de los endpoints de issues contra Multica `v0.14.3` (etapa 3)

### 11.1 Lectura del código

Comparé §2.2, §2.3, §6.3 a §6.8 y §7 con el código de `v0.14.3` (commit `5258ad93a`), el 2026-12-09. Las referencias son relativas a `server/` en ese commit. El contrato de los 13 endpoints es el mismo **[V-código]**. Estos archivos no cambiaron entre `v0.14.0` y `v0.14.3`: `internal/middleware/workspace.go`, `internal/handler/issue_trigger.go`, `internal/service/issue_trigger.go`, `internal/handler/admission.go`, `internal/handler/comment_idempotency.go`, `squad.go`, `project.go`.

**Cambios en `v0.14.3`:**

- `413` con `{"error","code":"field_too_long","field","max_chars"}` para `description` (issues) y `content` (comentarios) con más de 65536 caracteres. `internal/fieldlimit/fieldlimit.go:14,27`, `internal/handler/issue.go:3817`, `internal/handler/comment.go:1754`. El MCP responde "El texto es muy largo".
- `CommentResponse` suma `pinned_at`, `pinned_by_type` y `pinned_by_id`. El MCP no los usa.
- Las listas pueden leer de una réplica de lectura (`issue.go:1960`, `comment.go:1071`). Una lista justo después de una escritura puede no mostrarla **[I]**: no sé si producción tiene réplica.

**Correcciones a este documento (el código ya era así en `v0.14.0`):**

| Tema | Corrección | Referencia |
|---|---|---|
| `status_category` en la respuesta | No es la categoría: es el enum viejo de 7 valores. El MCP no lo usa. | `internal/issuestatus/issuestatus.go:183-205` |
| Filtro `status_categories` | Acepta `unstarted`, `started`, `done` y `closed`. `unstarted` = `backlog` + `todo`; `started` = `in_progress` + `in_review` + `blocked`. El MCP usa `unstarted,started` para "abiertos". | `issuestatus.go:134-181` |
| `preview-trigger` | `issue_ids` acepta sólo UUID. Un identificador (`MW-7`) se ignora sin error, y la vista previa dice que no arranca nada. El MCP manda siempre el UUID. | `internal/handler/issue_trigger.go:398-408` |
| `preview-trigger` | La respuesta no trae el nombre del agente. Para un squad, `agent_id` es el líder. | `issue_trigger.go:287-288` |
| `POST /api/issues` | No acepta `suppress_run` y no devuelve `run_outcome`. El MCP lee `GET /api/issues/{id}/active-task` después de crear. | `internal/handler/issue.go:124-126,4676` |
| Duplicados (`409 active_duplicate_issue`) | Mismo título normalizado, en el mismo proyecto y con el mismo padre. | `internal/issueguard/` (`LockAndFindActiveDuplicate`) |
| `trigger_outcomes` | Sólo cubre menciones explícitas (`@agente`, `@squad`). La ejecución del agente asignado o del autor del hilo no aparece. El MCP compara las tareas activas antes y después del comentario. | `internal/handler/comment.go:104-109,2395-2420` |
| Estado de un `outcome` | `queued`, `coalesced`, `deferred`, `steered` o `blocked`. Sólo `queued`, `coalesced` y `steered` arrancan ahora. `deferred` queda en espera (por ejemplo `backlog` o `run_suppressed`). | `internal/handler/admission.go:31-45` |
| Comentarios | No traen el nombre del autor: el MCP resuelve `author_id` con los miembros y los agentes. `roots_only` + `recent` da `400`. | `comment.go:30-103,481-483` |
| Proyectos | El campo del nombre es `title`, no `name`. | `internal/handler/project.go:26-50` |
| Estado de una tarea (antes **[I]**) | `queued`, `dispatched`, `running`, `waiting_local_directory`, `deferred`, `completed`, `failed`, `cancelled`. "Activa" = los cuatro primeros. | `migrations/128_comment_routing_escalation.up.sql:5-17` |
| `GET /api/issues/child-progress` (antes **[I]**) | `{"progress":[{"parent_issue_id","total","done"}]}`, sin parámetros, para todo el workspace. | `internal/handler/issue.go:2892-2934` |

### 11.2 Test de contrato

`internal/multica/contract_test.go` (`./test/contract/run.sh`, también en el CI) corre contra `v0.14.3` fijada por digest y verifica **[V-run]**, el 2026-12-09:

| Endpoint | Resultado |
|---|---|
| `GET /api/workspaces/{id}/members`, `GET /api/agents`, `GET /api/squads`, `GET /api/projects` | Devuelven los campos que usa el MCP. |
| `POST /api/issues/preview-trigger` | Con un miembro o en `backlog`: sin agentes. Con un agente: el id del agente. Con un identificador en `issue_ids`: sin agentes. |
| `POST /api/issues` | `201` con los campos de `Issue`. `409` con `code = active_duplicate_issue`. `413` con `code = field_too_long`. |
| `GET /api/issues/{id}` | Acepta el identificador en minúscula. `404` para un issue que no existe. |
| `GET /api/issues` | Filtros de categoría, asignado, tipo de asignado, proyecto y estado. |
| `PUT /api/issues/{id}` | A un agente: `run_outcome` con el agente y una tarea activa. A un miembro: sin `run_outcome`. |
| `GET /api/issues/{id}/active-task`, `/task-runs`, `GET /api/working-agents`, `GET /api/issues/child-progress` | Responden con la forma esperada. |
| `POST /api/issues/{id}/comments/trigger-preview` | Sin menciones: sin agentes. Con una mención: el agente, su nombre y `source = mention_agent`. |
| `POST /api/issues/{id}/comments` | `trigger_outcomes` con el agente mencionado. La misma `Idempotency-Key` devuelve el mismo comentario. |
| `GET /api/issues/{id}/comments?summary=true&recent=2` | El comentario con `author_type` y `author_id`. |
| Workspace del que el usuario no es miembro | `404`. |

Para crear un agente, el test registra un runtime con `POST /api/daemon/register` (con el JWT del usuario de prueba). Ningún agente corre: el runtime no existe.
