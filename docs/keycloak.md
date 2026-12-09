# Configuración de Keycloak para Multica MCP

Esta guía es para la persona que administra el realm `mikroways` de Keycloak. Un agente no aplica estos cambios: los aplica un humano.

La guía sigue el diseño (`docs/superpowers/specs/2026-12-04-multica-mcp-design.md`, §4.1 y §4.3, opción A) y las decisiones del 2026-12-09:

- **D2.** No hay control de grupo. Opera cualquier usuario del realm con `email_verified = true` y con cuenta en Multica.
- **D3.** Un único client público, compartido por todos los usuarios. El Owner de la organización de Claude agrega el conector una vez.

Leyenda:

- **[V]** verificado (corrido o leído), con la fecha.
- **[I]** inferido. Verificalo cuando apliques el paso.

## 1. Valores

| Dato | Valor |
|---|---|
| Realm | `mikroways` |
| Issuer | `https://idp.mikroways.net/auth/realms/mikroways` **[V 2026-12-09]** |
| JWKS | `https://idp.mikroways.net/auth/realms/mikroways/protocol/openid-connect/certs` **[V 2026-12-09]**: tiene una clave `RS256` de firma. |
| Client ID | `multica-mcp-claude` |
| Audiencia (recurso) | `multica-mcp`. Es distinta del client ID a propósito. |
| Client scope | `multica-mcp` |
| Redirect URI | `https://claude.ai/api/mcp/auth_callback` |
| URL del conector | `https://<host-del-mcp>/mcp`, por ejemplo `https://multica-mcp.mikroways.net/mcp` |

El servidor rechaza un token si falla uno de estos controles:

1. Firma con el JWKS del realm. Sólo `RS256`.
2. `iss` igual al issuer.
3. `exp` vigente, con 30 s de tolerancia.
4. `typ` igual a `Bearer`. Un ID token no pasa.
5. `aud` contiene `multica-mcp`.
6. `azp` igual a `multica-mcp-claude`.
7. `email` presente y `email_verified` igual a `true` (booleano). Si falla, el servidor responde `403`.

Por eso los pasos 2 y 3 son obligatorios.

## 2. Crear el client scope `multica-mcp`

1. Entrá a la consola de administración y elegí el realm `mikroways`.
2. Abrí **Client scopes**.
3. Hacé clic en **Create client scope**.
4. Completá:
   - **Name**: `multica-mcp`.
   - **Type**: `None`.
   - **Protocol**: `OpenID Connect`.
   - **Display on consent screen**: `Off`.
   - **Include in token scope**: `On`.
5. Hacé clic en **Save**.

### 2.1 Mapper de audiencia

1. En el client scope `multica-mcp`, abrí la pestaña **Mappers**.
2. Hacé clic en **Configure a new mapper** (o **Add mapper** > **By configuration**).
3. Elegí **Audience**.
4. Completá:
   - **Name**: `audience-multica-mcp`.
   - **Included Client Audience**: vacío.
   - **Included Custom Audience**: `multica-mcp`.
   - **Add to ID token**: `Off`.
   - **Add to access token**: `On`.
   - **Add to token introspection**: `On`.
5. Hacé clic en **Save**.

### 2.2 Mapper de `email`

1. En **Mappers**, hacé clic en **Add mapper** > **By configuration**.
2. Elegí **User Property**.
3. Completá:
   - **Name**: `email`.
   - **Property**: `email`.
   - **Token Claim Name**: `email`.
   - **Claim JSON Type**: `String`.
   - **Add to ID token**: `Off`.
   - **Add to access token**: `On`.
   - **Add to userinfo**: `Off`.
4. Hacé clic en **Save**.

### 2.3 Mapper de `email_verified`

1. En **Mappers**, hacé clic en **Add mapper** > **By configuration**.
2. Elegí **User Property**.
3. Completá:
   - **Name**: `email verified`.
   - **Property**: `emailVerified`.
   - **Token Claim Name**: `email_verified`.
   - **Claim JSON Type**: `boolean`.
   - **Add to ID token**: `Off`.
   - **Add to access token**: `On`.
   - **Add to userinfo**: `Off`.
4. Hacé clic en **Save**.

**Importante:** el tipo tiene que ser `boolean`. Con `String`, el token trae `"true"` y el servidor responde `403`.

No agregues un mapper de grupos (decisión D2).

## 3. Crear el client `multica-mcp-claude`

### 3.1 Datos generales

1. Abrí **Clients**.
2. Hacé clic en **Create client**.
3. Completá:
   - **Client type**: `OpenID Connect`.
   - **Client ID**: `multica-mcp-claude`.
   - **Name**: `Claude (Multica MCP)`.
4. Hacé clic en **Next**.

### 3.2 Capacidades

1. Completá:
   - **Client authentication**: `Off`. Es un client público, sin secret.
   - **Authorization**: `Off`.
   - **Standard flow**: `On`.
   - **Direct access grants**: `Off`.
   - **Implicit flow**: `Off`.
   - **OAuth 2.0 Device Authorization Grant**: `Off`.
   - **OIDC CIBA Grant**: `Off`.
2. Hacé clic en **Next**.

### 3.3 Login

1. Completá:
   - **Root URL**: vacío.
   - **Home URL**: vacío.
   - **Valid redirect URIs**: `https://claude.ai/api/mcp/auth_callback`. Una sola entrada, exacta, sin comodines.
   - **Valid post logout redirect URIs**: vacío.
   - **Web origins**: vacío.
2. Hacé clic en **Save**.

### 3.4 PKCE y vida de los tokens

Que el realm publique `S256` sólo indica que Keycloak lo soporta. Si el client no exige PKCE, Keycloak acepta un login sin `code_challenge`. Por eso el client tiene que exigirlo.

#### PKCE

1. En el client, abrí la pestaña **Settings**.
2. En **Capability config**, activá el switch **PKCE Method** (`pkceRequired`) **[I]**.
3. En el selector que aparece, elegí `S256` (**Proof Key for Code Exchange Code Challenge Method**, atributo `pkce.code.challenge.method`). No uses `plain`.
4. En la misma pestaña, verificá que **Consent required** está en `Off`.
5. Hacé clic en **Save**.

La ubicación (pestaña **Settings**, **Capability config**) y el atributo `pkce.code.challenge.method` están **[V 2026-12-09]** en la consola de administración de `idp.mikroways.net`. El texto exacto del switch y del selector es **[I]**. En otras versiones de Keycloak el campo está en **Advanced > Advanced settings**.

#### Vida del token y de la sesión

1. En el client, abrí la pestaña **Advanced**.
2. En **Advanced settings**, completá:
   - **Access Token Lifespan**: `5` minutos.
   - **Client Session Idle**: vacío.
   - **Client Session Max**: vacío.
3. Hacé clic en **Save** en esa sección.

Con **Client Session Idle** y **Client Session Max** vacíos, el client hereda los valores del realm (**Realm settings > Sessions > SSO Session Idle** y **SSO Session Max**).

Si querés valores propios, cada uno tiene que ser menor o igual que el valor del realm. Si es mayor, Keycloak no guarda el cambio y muestra un error como este:

> La vida útil máxima de la sesión del cliente no puede exceder la vida útil máxima de la sesión SSO del Realm.

Antes de poner un valor propio, leé los dos valores del realm en **Realm settings > Sessions**.

Cuando vence la sesión, Claude pide entrar otra vez con Keycloak. La vinculación con Multica no se pierde.

### 3.5 Client scopes del client

1. En el client, abrí la pestaña **Client scopes**.
2. Hacé clic en **Add client scope**.
3. Elegí `multica-mcp` y agregalo como **Default**.
4. Verificá que `basic`, `email` y `profile` están como **Default**. `basic` pone el claim `sub` en Keycloak 25 o posterior **[I]**.
5. Si `offline_access` aparece en la lista, quitalo (**Remove**). El client no debe recibir refresh tokens de larga duración.
6. Opcional: quitá los scopes que el conector no usa (`roles`, `web-origins`, `address`, `phone`, `microprofile-jwt`, `acr`, `organization`).

### 3.6 Full scope

1. En la pestaña **Client scopes**, abrí `multica-mcp-claude-dedicated`.
2. Abrí la pestaña **Scope**.
3. Poné **Full scope allowed** en `Off`.

## 4. Verificar que el scope no es del realm

El scope `multica-mcp` tiene que tener el tipo `None` en la lista del realm. Si tiene `Default` u `Optional`, cualquier client del realm recibe tokens con `aud = multica-mcp`.

1. En el menú de la izquierda del realm, abrí **Client scopes**. No uses la pestaña **Client scopes** del client `multica-mcp-claude`.
2. Buscá la fila `multica-mcp`.
3. Leé la columna **Assigned type**.
4. Si dice `None`, no cambies nada. Es lo esperado: el paso 2 crea el scope con **Type** `None`.
5. Si dice `Default` u `Optional`, abrí el desplegable de esa columna y elegí `None`.

El valor `None` está sólo en el desplegable de la columna **Assigned type**. No está en estos dos lugares:

- El menú de tres puntos de la fila (**Change type to**) ofrece sólo `Default` y `Optional`.
- En la pestaña **Client scopes** del client, `multica-mcp` tiene que estar como `Default` (sección 3.5). Eso es correcto. Ahí `None` no existe.

Si el desplegable de la columna no muestra `None`, anotá el valor actual y las opciones que ves, y avisá en el issue.

La ubicación de `None` (sólo en el desplegable de la columna) está **[V 2026-12-09]** en el código de la consola de administración de `idp.mikroways.net`. Los textos de pantalla (**Assigned type**, **Change type to**) son **[I]**.

## 5. Verificar el token sin hacer login

1. Abrí **Clients** > `multica-mcp-claude` > **Client scopes** > **Evaluate**.
2. En **Users**, elegí un usuario de prueba con email verificado.
3. Abrí **Generated access token**.
4. Verificá estos claims:

| Claim | Valor esperado |
|---|---|
| `iss` | `https://idp.mikroways.net/auth/realms/mikroways` |
| `typ` | `Bearer` |
| `aud` | contiene `multica-mcp` |
| `azp` | `multica-mcp-claude` |
| `sub` | presente |
| `email` | el email del usuario |
| `email_verified` | `true` (sin comillas) |
| `exp` - `iat` | `300` (5 minutos) |
| `scope` | contiene `multica-mcp` y no contiene `offline_access` |

5. Abrí **Generated ID token**. Verificá que `aud` es `multica-mcp-claude` y que no contiene `multica-mcp`.

No copies el token generado a un issue, a un chat ni a un archivo.

## 6. Agregar el conector en Claude (Owner de la organización)

Esta sección es para el Owner de la organización de Claude. Los nombres de las pantallas de Claude son **[I]**: verificalos cuando hagas el paso.

1. Abrí **Organization settings** > **Connectors**.
2. Hacé clic en **Add custom connector**.
3. Completá:
   - **Name**: `Multica`.
   - **URL**: `https://<host-del-mcp>/mcp`.
4. Abrí **Advanced settings** ("Your own OAuth client").
5. Completá:
   - **OAuth Client ID**: `multica-mcp-claude`.
   - **OAuth Client Secret**: vacío.
6. Hacé clic en **Add**.

Cada miembro de la organización:

1. Abre **Settings** > **Connectors**.
2. Busca `Multica` y hace clic en **Connect**.
3. Hace login en Keycloak.

## 7. Descubrimiento del servidor de autorización

Claude lee `https://<host-del-mcp>/.well-known/oauth-protected-resource/mcp`. Ahí encuentra el issuer. Después busca la metadata del issuer. Resultado de las URL que prueba un cliente MCP **[V 2026-12-09]**:

| URL | Resultado |
|---|---|
| `https://idp.mikroways.net/.well-known/oauth-authorization-server/auth/realms/mikroways` | `404` |
| `https://idp.mikroways.net/.well-known/openid-configuration/auth/realms/mikroways` | `404` |
| `https://idp.mikroways.net/auth/realms/mikroways/.well-known/openid-configuration` | `200` |

La spec de MCP (2025-11-25) pide probar las tres. Que Claude encuentre la tercera es **[I]**. Si el login falla antes de la pantalla de Keycloak:

1. Agregá en el ingress del IdP un rewrite de `/.well-known/oauth-authorization-server/auth/realms/mikroways` a `/auth/realms/mikroways/.well-known/openid-configuration`.
2. Probá el conector otra vez.

## 8. Registro dinámico de clients (DCR)

Esta configuración no usa DCR. El realm publica un `registration_endpoint` **[V 2026-12-09]**. Con un client ID cargado en el conector, Claude no registra un client nuevo **[I]**. No cambies las políticas de DCR del realm para este conector.

## 9. Valores del Helm chart

| Valor del chart | Valor |
|---|---|
| `config.resourceURL` | `https://<host-del-mcp>/mcp` |
| `config.oidc.issuer` | `https://idp.mikroways.net/auth/realms/mikroways` |
| `config.oidc.audience` | `multica-mcp` |
| `config.oidc.allowedAZP` | `[multica-mcp-claude]` |
| `config.oidc.allowedAlgs` | `[RS256]` |

Los valores de Multica, las claves, la base y la NetworkPolicy están en `docs/deploy.md`.

## 10. Verificado e inferido

Verificado el 2026-12-09:

- El issuer, el JWKS, la clave `RS256` y el soporte de `S256` (metadata pública del realm).
- Las tres URL de descubrimiento de la sección 7.
- El servidor rechaza cada token mal formado de la sección 1 (tests unitarios del repo).

Inferido, para verificar en la prueba manual:

- Que Claude acepta un client público sin secret.
- Que Claude encuentra la metadata del issuer con path.
- Los nombres de las pantallas de Claude de la sección 6.
- Que `basic` pone `sub` en la versión de Keycloak del realm (la versión no se conoce).
