# Seguimiento upstream: varios workspaces en el MCP oficial de Multica

Desde la versión v0.15.0, Multica tiene su propio MCP remoto. Hoy cada autorización OAuth de ese MCP da acceso a 1 solo workspace. Este MCP opera en todos los workspaces del usuario con 1 sola conexión.

El workflow `upstream-mcp-multiworkspace-watch` (`.github/workflows/upstream-mcp-multiworkspace-watch.yml`) avisa cuando hay movimiento upstream en el soporte de varios workspaces. El aviso es un issue de seguimiento en este repo.

## Qué vigila

En el repo [`multica-ai/multica`](https://github.com/multica-ai/multica):

- El issue [#12898](https://github.com/multica-ai/multica/issues/12898): pide elegir varios workspaces, o todos, en el consentimiento de `/mcp`.
- El PR [#12905](https://github.com/multica-ai/multica/pull/12905): `feat(mcp): support multi-workspace OAuth authorization`.
- Los releases.

## Qué cuenta como movimiento

| Movimiento | Regla |
|---|---|
| Cambio de estado | El issue o el PR se cierra, se mergea o se reabre. Un merge también cierra el PR: el aviso dice sólo "mergeado". |
| Revisión | El PR recibe una revisión enviada (`APPROVED`, `CHANGES_REQUESTED`, `COMMENTED` o `DISMISSED`). Una revisión `PENDING` no cuenta. |
| Comentario de un maintainer | Un comentario en el issue o en el PR con `author_association` `OWNER`, `MEMBER` o `COLLABORATOR`. |
| Release | Un release publicado (no borrador) tiene en sus notas una línea con el tema y con `mcp` u `oauth`, o una línea con `#12898` o `#12905`. |

Para un release, el tema es `multi-workspace`, `multiple workspaces`, `all workspaces`, `workspace_ids` o `all_workspaces`, sin distinguir mayúsculas. Las notas de Multica tienen 1 cambio por línea. Una línea con el tema y sin `mcp` ni `oauth` habla de otra parte de Multica. Por ejemplo, `v0.1.8` y `v0.1.9` dicen `multi-workspace` del daemon y de la web, y `v0.3.35` dice `multiple workspaces` de la app de GitHub.

Límites:

- Un comentario de `multica-team[bot]` no cuenta. GitHub lo marca como `CONTRIBUTOR`, no como maintainer.
- Un comentario de revisión en una línea del código no cuenta solo. Cuenta la revisión que lo contiene.
- Un comentario editado no cuenta otra vez. La regla usa la fecha de creación.

## Cómo funciona

1. El workflow corre todos los días a las 07:41 UTC, sólo en `Mikroways/multica-mcp`. También corre a mano.
2. Busca un issue abierto que creó el propio workflow (autor `github-actions[bot]`), con el label `upstream-watch` y con la marca `<!-- mcp-multiworkspace-watch last-notice: <fecha> -->` en el cuerpo. Si hay más de 1, usa el más viejo.
3. Lee el estado de upstream. Sólo hace pedidos `GET` a `multica-ai/multica`.
4. Si no hay issue de seguimiento, crea el label `upstream-watch` si falta y crea el issue con el estado actual. No agrega un comentario.
5. Si hay issue de seguimiento, busca movimiento entre la fecha de la marca y la hora de la corrida.
6. Si no hay movimiento, no escribe nada.
7. Si hay movimiento, agrega 1 comentario con la lista de movimientos, los links y el estado actual. Después actualiza el cuerpo del issue: estado actual y marca nueva, con la hora de la corrida.

### La marca del último aviso

La marca es una fecha UTC en un comentario HTML del cuerpo del issue de seguimiento. GitHub no muestra el comentario HTML.

- El workflow no necesita otra infraestructura: ni base de datos, ni cache, ni artefactos, ni commits.
- La marca cambia sólo cuando el workflow agrega un aviso. Sin aviso, la corrida siguiente busca desde la misma fecha.
- Límite: si la API muestra un movimiento tarde, con una fecha anterior a la marca nueva, ese movimiento no genera aviso. El estado actual del cuerpo y del comentario siguiente sí lo refleja.
- El workflow escribe primero el comentario y después la marca. Si la actualización de la marca falla, la corrida siguiente repite el aviso. Un aviso repetido es mejor que un aviso perdido.
- Una marca con un formato inválido detiene la corrida con un error. El formato es `AAAA-MM-DDTHH:MM:SSZ`.

### Errores de la API de GitHub

- Lectura: ante un error `5xx`, un `429` o un error de red, el script espera y reintenta. Hace hasta 3 reintentos por pedido, con esperas de 10, 30 y 60 segundos. Si el último falla, la corrida termina con error y no escribe nada.
- Lectura con otro error `4xx` (por ejemplo `404`): el script no reintenta. La corrida termina con error.
- Escritura: el script no reintenta. GitHub puede crear el issue o el comentario y después responder con un error: un reintento lo duplicaría.
- Una corrida que falla no cambia la marca. La corrida siguiente busca desde la misma fecha.

### Lo que el workflow no hace

- No escribe en `multica-ai/multica`.
- No menciona usuarios con `@`. Un `@login` en un issue notifica a esa persona en GitHub.
- No pone links clickeables a `multica-ai/multica` en el issue de seguimiento. Un link a un issue o a un PR agrega una referencia en el issue o PR de upstream. Los links van como texto, entre backticks: copialos al navegador.

## Permisos

| Job | Permisos | Para qué |
|---|---|---|
| `test` | `contents: read` | Checkout, `shellcheck` y los tests del filtro. |
| `watch` | `contents: read`, `issues: write` | Checkout del script. Crear el label, crear el issue, comentar y actualizar el cuerpo. |

El workflow usa sólo `GITHUB_TOKEN`. No usa otros secretos. El token no aparece en los logs: `gh` lo lee de `GH_TOKEN` y el script no lo imprime.

Un pull request que cambia el control corre sólo el job `test`.

## Correr a mano

1. En GitHub, abrí **Actions** > **upstream-mcp-multiworkspace-watch**.
2. Hacé clic en **Run workflow**.
3. Leé el resumen de la corrida: dice si creó el issue, si comentó o si no hubo movimiento.

Para probar un aviso, editá el cuerpo del issue de seguimiento y poné una fecha vieja en la marca. Por ejemplo: `<!-- mcp-multiworkspace-watch last-notice: 2026-01-01T00:00:00Z -->`. La corrida siguiente comenta 1 vez y pone la marca nueva.

## Qué hacer cuando llega un aviso

1. Leé el comentario: dice qué cambió y tiene los links.
2. Si upstream mergeó el soporte de varios workspaces, o un release lo incluye, abrí un issue en Multica para revisar el plan del proyecto. El MCP oficial puede cubrir el caso de varios workspaces.
3. Si upstream cerró el pedido sin merge, cerrá el issue de seguimiento y dejá el motivo.
4. Si el aviso no tiene relación con el tema, ajustá `RELEASE_TOPIC_PATTERN` o `RELEASE_CONTEXT_PATTERN` en el workflow.

Para dejar de vigilar, cerrá el issue de seguimiento y desactivá el workflow (**Actions** > **upstream-mcp-multiworkspace-watch** > **Disable workflow**). Si cerrás el issue y el workflow sigue activo, la corrida siguiente crea un issue nuevo.

## Desarrollo

El script `.github/scripts/mcp-multiworkspace-watch.sh` lee upstream con `gh api` y escribe el issue. El filtro `.github/scripts/mcp-multiworkspace-watch.jq` decide qué es movimiento y escribe el texto.

Hay 2 tests. Ninguno llama a la API de GitHub:

- `mcp-multiworkspace-watch_test.sh` prueba el filtro con los datos de `.github/scripts/testdata/upstream.json`.
- `mcp-multiworkspace-watch-script_test.sh` corre el script con un `gh` falso (`.github/scripts/testdata/fake-gh`). Prueba la primera corrida, una corrida sin cambios, una marca vieja, una marca inválida, un issue de otro autor y los errores de la API. También verifica que el script no escribe en `multica-ai/multica` y que el token no aparece en ninguna salida.

```bash
.github/scripts/mcp-multiworkspace-watch_test.sh
.github/scripts/mcp-multiworkspace-watch-script_test.sh
shellcheck .github/scripts/mcp-multiworkspace-watch*.sh .github/scripts/testdata/fake-gh
```

El job `test` del workflow corre los 2 tests y `shellcheck`.
