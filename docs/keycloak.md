# Configuración de Keycloak para Multica MCP

Esta guía es para la persona que administra el realm `mikroways` de Keycloak.

La configuración tiene dos reglas:

- No hay control de grupo. Opera cualquier usuario del realm con `email_verified = true` y con cuenta en Multica.
- Hay un único client público, compartido por todos los usuarios. El Owner de la organización de Claude agrega el conector una vez.

## 1. Valores

| Dato | Valor |
|---|---|
| Realm | `mikroways` |
| Issuer | `https://idp.mikroways.net/auth/realms/mikroways` |
| JWKS | `https://idp.mikroways.net/auth/realms/mikroways/protocol/openid-connect/certs`. Tiene una clave `RS256` de firma. |
| Client ID | `multica-mcp-claude` |
| Audiencia (recurso) | `multica-mcp`. Es distinta del client ID a propósito. |
| Client scope | `multica-mcp` |
| Redirect URI | `https://claude.ai/api/mcp/auth_callback` |
| URL del conector | La de tu despliegue (`config.resourceURL`). En esta guía: `https://multica-mcp.example.com/mcp` (ejemplo). |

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

No agregues un mapper de grupos.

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
   - **Valid redirect URIs**: `https://claude.ai/api/mcp/auth_callback`. Una sola entrada, exacta, sin comodines. Claude web, desktop y móvil usan esta URI ([doc de Anthropic](https://claude.com/docs/connectors/building/authentication#callback-urls)). Claude Code usa otra URI (loopback) y esta guía no la configura.
   - **Valid post logout redirect URIs**: vacío.
   - **Web origins**: vacío.
2. Hacé clic en **Save**.

### 3.4 PKCE y vida de los tokens

Que el realm publique `S256` sólo indica que Keycloak lo soporta. Si el client no exige PKCE, Keycloak acepta un login sin `code_challenge`. Por eso el client tiene que exigirlo.

#### PKCE

1. En el client, abrí la pestaña **Settings**.
2. En **Capability config**, activá el switch **PKCE Method** (`pkceRequired`).
3. En el selector que aparece, elegí `S256` (**Proof Key for Code Exchange Code Challenge Method**, atributo `pkce.code.challenge.method`). No uses `plain`.
4. En la misma pestaña, verificá que **Consent required** está en `Off`.
5. Hacé clic en **Save**.

En otras versiones de Keycloak, el campo está en **Advanced** > **Advanced settings**.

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
4. Verificá que `basic`, `email` y `profile` están como **Default**. En la sección 5, verificá que el token tiene `sub`.
5. Si `offline_access` aparece en la lista, quitalo (**Remove**). El client no debe recibir refresh tokens de larga duración. Si después el login falla con `invalid_scope`, aplicá la [sección 10](#10-probar-el-conector), paso 5.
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

El valor `None` está sólo en el desplegable de la columna **Assigned type**.

Si el desplegable no muestra `None`, no agregues el conector en Claude. Cualquier client del realm puede recibir tokens para el MCP. Pedí ayuda a quien opera el MCP.

## 5. Verificar el token sin hacer login

1. Abrí **Clients** > `multica-mcp-claude` > **Client scopes** > **Evaluate**.
2. En **Users**, elegí un usuario de prueba con email verificado.
3. Abrí **Generated access token**.
4. Verificá los claims de la tabla de abajo.
5. Abrí **Generated ID token**. Verificá que `aud` es `multica-mcp-claude` y que no contiene `multica-mcp`.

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

No copies el token generado a un issue, a un chat ni a un archivo.

## 6. Agregar el conector en Claude

Los pasos del Owner de la organización de Claude y de cada miembro están en el [README](../README.md#agregar-el-conector-en-claude).

## 7. Descubrimiento del servidor de autorización

Claude lee `https://multica-mcp.example.com/.well-known/oauth-protected-resource/mcp` (con el host de tu despliegue). Ahí encuentra el issuer. Después busca la metadata del issuer. Un cliente MCP prueba estas URL:

| URL | Resultado |
|---|---|
| `https://idp.mikroways.net/.well-known/oauth-authorization-server/auth/realms/mikroways` | `404` |
| `https://idp.mikroways.net/.well-known/openid-configuration/auth/realms/mikroways` | `404` |
| `https://idp.mikroways.net/auth/realms/mikroways/.well-known/openid-configuration` | `200` |

La spec de MCP (2025-11-25) pide probar las tres.

Claude consulta el IdP y el MCP desde las [IP de salida de Anthropic](https://platform.claude.com/docs/en/api/ip-addresses#outbound-ip-addresses) (`160.79.104.0/21` y `153.61.208.0/20`). Si un WAF, una allowlist o una regla de red del IdP o del Ingress del MCP bloquea esas IP, el login falla antes de la pantalla de Keycloak. Permití esas IP en los dos.

Si el login falla antes de la pantalla de Keycloak y las IP de Anthropic no están bloqueadas:

1. Agregá en el IdP una ruta que lleve `/.well-known/oauth-authorization-server/auth/realms/mikroways` a `/auth/realms/mikroways/.well-known/openid-configuration`. Con ingress-nginx, agregá este Ingress en el namespace de Keycloak:

   ```yaml
   apiVersion: networking.k8s.io/v1
   kind: Ingress
   metadata:
     name: keycloak-oauth-metadata
     annotations:
       nginx.ingress.kubernetes.io/rewrite-target: /auth/realms/mikroways/.well-known/openid-configuration
   spec:
     ingressClassName: nginx
     tls:
       - hosts: [idp.mikroways.net]
         secretName: <secret-tls-del-idp>
     rules:
       - host: idp.mikroways.net
         http:
           paths:
             - path: /.well-known/oauth-authorization-server/auth/realms/mikroways
               pathType: Exact
               backend:
                 service:
                   name: <service-de-keycloak>
                   port:
                     name: <puerto-http-de-keycloak>
   ```

   Completá `<secret-tls-del-idp>`, `<service-de-keycloak>` y `<puerto-http-de-keycloak>` con los valores del Ingress actual de Keycloak.
2. Verificá que la URL responde `200`:

   ```bash
   curl -s -o /dev/null -w '%{http_code}\n' https://idp.mikroways.net/.well-known/oauth-authorization-server/auth/realms/mikroways
   ```

3. Probá el conector otra vez.

## 8. Registro dinámico de clients (DCR)

Esta configuración no usa DCR. El realm publica un `registration_endpoint`, pero con un client ID cargado en el conector Claude usa ese client y no registra uno nuevo ([doc de Anthropic](https://claude.com/docs/connectors/building/authentication#custom-connectors)). No cambies las políticas de DCR del realm para este conector.

## 9. Valores del Helm chart

| Valor del chart | Valor |
|---|---|
| `config.resourceURL` | La URL de tu despliegue, por ejemplo `https://multica-mcp.example.com/mcp` |
| `config.oidc.issuer` | `https://idp.mikroways.net/auth/realms/mikroways` |
| `config.oidc.audience` | `multica-mcp` |
| `config.oidc.allowedAZP` | `[multica-mcp-claude]` |
| `config.oidc.allowedAlgs` | `[RS256]` |

Los valores de Multica, las claves, la base y la NetworkPolicy están en [docs/deploy.md](deploy.md).

## 10. Probar el conector

1. Agregá el conector en Claude con un usuario de prueba que tiene el email verificado ([README](../README.md#agregar-el-conector-en-claude)).
2. En una conversación, decí "¿mi cuenta de Multica está vinculada?". Resultado esperado: Claude usa `estado_cuenta` y dice que la cuenta no está vinculada.
3. Conectate con un usuario que no tiene el email verificado. Resultado esperado: el MCP responde `403` y Claude no puede usar las herramientas.
4. Si el paso 2 falla antes de la pantalla de Keycloak, aplicá la [sección 7](#7-descubrimiento-del-servidor-de-autorización): primero las IP de Anthropic y después la ruta de la metadata.
5. Si el paso 2 falla en Keycloak con `invalid_scope`, no cambies nada todavía. Avisá a quien es responsable del proyecto y esperá su decisión. Claude pide `offline_access` porque el realm lo publica en `scopes_supported`, y el client no tiene ese scope (sección 3.5). Hay dos opciones. Decide quien es responsable del proyecto, no la persona que sigue esta guía:
   - **Opción A.** Agregar `offline_access` al client `multica-mcp-claude` como **Optional**. Claude recibe un refresh token de larga duración (offline). Ese token sigue válido después de que vence la sesión de Keycloak, hasta que alguien lo revoca o vence la sesión offline del realm.
   - **Opción B.** Sacar `offline_access` de `scopes_supported` del realm. En **Client scopes** > `offline_access` > **Settings**, poné **Include in OpenID Provider Metadata** en `Off`. El cambio vale para todo el realm: otros clients que leen la metadata dejan de ver `offline_access`, pero lo pueden pedir igual. Verificá el resultado:

     ```bash
     curl -s https://idp.mikroways.net/auth/realms/mikroways/.well-known/openid-configuration | jq '.scopes_supported | index("offline_access")'
     ```

     Resultado esperado: `null`.
