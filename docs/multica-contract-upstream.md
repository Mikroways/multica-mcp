# Control de contrato con la API de Multica

El MCP usa la API interna de Multica. Esa API no tiene versión ni contrato publicado. Multica publica 2 o 3 releases por semana. Este control avisa cuando un release nuevo rompe lo que usa el MCP.

## Qué hace

El workflow `.github/workflows/multica-contract-upstream.yml` tiene 2 jobs:

- `test` corre la imagen de Multica y los tests (pasos 1 a 7). Sólo puede leer el repo.
- `report` abre el issue o comenta (paso 8). Corre sólo si los tests fallan 2 veces. No hace checkout y no corre código del repo ni de Multica.

El workflow hace estos pasos:

1. Corre todos los días a las 07:37 UTC, sólo en `Mikroways/multica-mcp`. En un fork corre sólo a mano.
2. Lee el último release de `multica-ai/multica`.
3. Compara el release con la versión fijada (`MULTICA_PINNED_TAG` en `test/contract/multica.env`). Si son iguales, termina en verde.
4. Lee el digest de la imagen `ghcr.io/multica-ai/multica-backend:<tag>`. Si la imagen todavía no existe, deja un aviso y termina en verde. La corrida del día siguiente prueba otra vez.
5. Lee el commit del label `org.opencontainers.image.revision` de la imagen.
6. Corre `test/contract/run.sh` con `MULTICA_CONTRACT_IMAGE` (la imagen por digest) y `MULTICA_CONTRACT_COMMIT` (los primeros 9 caracteres del commit).
7. Si los tests fallan, los corre una vez más.
8. Si los tests fallan 2 veces, el job `test` pasa al job `report` el tag, la imagen, el commit y los nombres de los tests que fallaron. El job `report` valida esos valores otra vez y busca un issue abierto con el label `upstream-contract` y el título `Contrato con la API de Multica roto en <tag>`:
   - Si no existe, crea el issue.
   - Si existe, agrega un comentario.
   - Después, el run termina en rojo.
9. Si los tests pasan, no hace nada más y termina en verde.

El issue y el comentario tienen el tag, la imagen, el commit esperado, el link al run y los nombres de los tests que fallaron. No tienen líneas del log.

### Permisos

- Job `test`: `contents: read`, para el checkout y para leer los releases públicos.
- Job `report`: `issues: write`, para crear el label, el issue y el comentario.

El token que escribe issues nunca está en la máquina que corre la imagen de Multica. Así, una imagen de upstream no puede usar ese token.

El workflow usa sólo `GITHUB_TOKEN`. No usa otros secretos. Lee datos públicos de `multica-ai/multica` y de `ghcr.io`. No escribe en `multica-ai/multica`.

`run.sh` genera el código de desarrollo y las contraseñas de cada corrida. En GitHub Actions, `run.sh` los oculta en el log con `::add-mask::`.

## Cómo se corre a mano

En GitHub: **Actions** → **multica-contract-upstream** → **Run workflow**.

Con la CLI de GitHub:

```bash
# El último release. Si es la versión fijada, termina sin correr los tests.
gh workflow run multica-contract-upstream.yml --repo Mikroways/multica-mcp

# Un release determinado. Corre los tests aunque sea la versión fijada.
gh workflow run multica-contract-upstream.yml --repo Mikroways/multica-mcp -f tag=v0.19.0
```

La entrada `commit` reemplaza el commit esperado. Sirve sólo para simular una falla: con un commit incorrecto, `TestContractLinkingFlow` falla y el workflow abre el issue.

```bash
gh workflow run multica-contract-upstream.yml --repo <cuenta>/multica-mcp -f tag=v0.19.0 -f commit=000000000
```

En un fork, los issues tienen que estar habilitados (**Settings** → **Features** → **Issues**).

Para correr los tests contra otro release en tu máquina:

```bash
MULTICA_CONTRACT_IMAGE=ghcr.io/multica-ai/multica-backend:<tag> \
MULTICA_CONTRACT_COMMIT=<primeros 9 caracteres del commit> \
  ./test/contract/run.sh
```

## Qué hacer cuando abre un issue

1. Abrí el run del issue y leé el log del paso **Contract tests (try 2)** del job `test`.
2. Decidí si la falla es del contrato o del entorno:
   - Del entorno: la imagen no bajó, Multica no arrancó, o el test esperó demasiado. Corré el workflow otra vez a mano con `-f tag=<tag>`. Si pasa, cerrá el issue con un comentario.
   - Del contrato: un endpoint cambió de ruta, de parámetros o de respuesta. Seguí con el paso 3.
3. Buscá el cambio en el código de Multica entre la versión fijada y el release nuevo:

   ```bash
   git -C <copia de multica-ai/multica> diff <versión fijada>..<tag> -- server/cmd/server/router.go server/internal/handler
   ```

4. Corregí el cliente (`internal/multica`) y las herramientas (`internal/tools`). Actualizá el fake de Multica (`internal/multica/multicatest`) con el comportamiento nuevo.
5. En el mismo PR, subí la versión fijada en `test/contract/multica.env`:
   - `MULTICA_PINNED_TAG`: el tag del release.
   - `MULTICA_PINNED_IMAGE`: la imagen por digest del índice multi-arquitectura (`docker buildx imagetools inspect ghcr.io/multica-ai/multica-backend:<tag>`).
   - `MULTICA_PINNED_COMMIT`: los primeros 9 caracteres del label `org.opencontainers.image.revision`.

   El issue ya tiene la imagen por digest y el commit. Usalos si tu `docker` no tiene `buildx imagetools` (por ejemplo, si es podman).
6. Actualizá el `README.md`:
   - En la sección **Qué hace**, la versión de Multica.
   - En [Versiones y compatibilidad con Multica](../README.md#versiones-y-compatibilidad-con-multica), la máxima de la fila **próximo release**. Si la tabla no tiene esa fila, agregala arriba de las otras, con la mínima de la fila siguiente.
7. Corré `./test/contract/run.sh` y `go test ./...`.
8. Cerrá el issue con el link al PR.

Si la instancia de Multica de la organización no va a usar ese release, dejá el issue abierto con un comentario. El workflow agrega un comentario por día mientras el release siga roto y sea el último.

## Cuándo subir la versión fijada sin falla

El workflow corre los tests todos los días mientras el último release no es la versión fijada. Para dejar de correrlos, subí la versión fijada al release nuevo cuando la organización actualiza Multica. Seguí los pasos 5 a 7 de la sección anterior.
