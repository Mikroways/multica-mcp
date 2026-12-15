# Inventario de imágenes

Esta página lista las imágenes de contenedor que publica este repo, con su versión y el resultado del último scan de vulnerabilidades.

## Imágenes

| Imagen | Tag | Último scan | HIGH / CRITICAL |
|---|---|---|---|
| `ghcr.io/mikroways/multica-mcp` | `0.4.0` | 2026-12-15 | 0 / 0 |

Digests de `0.4.0`:

- Digest:

  ```text
  sha256:cd3579ff88d74dad039138bf0c3497faec1526229f037a5e987e99fd868e1cde
  ```

- Imagen base:

  ```text
  gcr.io/distroless/static-debian13:nonroot
  ```

- Digest de la imagen base:

  ```text
  sha256:89e00a7e78df216bcbf495e7f43135f03ddbd3e98024a4104731872d6c8cf3c6
  ```

Notas:

- La tabla tiene sólo la última versión publicada. La versión anterior publicada es `0.3.0`. El scan semanal no la escanea.
- La imagen base es la del stage final del `Dockerfile` en el tag Git `v0.4.0`. El stage de build usa `docker.io/library/golang:1.27.5-trixie@sha256:523e75d7317f946a01ec5c2be132f9b54a7440a23c82cc1c05410652921e8001`. Esa imagen no queda en la imagen final.
- El digest es el del índice de la imagen en `ghcr.io` (el que muestra `docker buildx imagetools inspect`).

## Scan semanal

El workflow `image-scan` (`.github/workflows/image-scan.yml`) escanea la última imagen publicada todos los lunes a las 06:23 UTC:

1. Busca en `ghcr.io` el último tag con forma `<MAJOR>.<MINOR>.<PATCH>`.
2. Corre `trivy image` sobre esa imagen, con todas las severidades.
3. Guarda el reporte como artefacto de la corrida, por 90 días: `trivy-<tag>.json` y `trivy-<tag>.txt`.
4. Escribe un resumen de la corrida: tag, digest, fecha del scan, cantidad de HIGH y CRITICAL, y las líneas `FROM` del `Dockerfile`.
5. Falla si hay una vulnerabilidad HIGH o CRITICAL con versión corregida. Es la misma regla del build de los pull requests.

El workflow no hace commit ni push, y no publica imágenes. Sólo tiene permiso `contents: read`. La imagen es pública: no necesita `packages: read`.

Para escanear otra versión, corré el workflow a mano: **Actions** > **image-scan** > **Run workflow**, con el tag en `tag` (por ejemplo `0.3.0`).

## Cómo leer el último reporte

1. En GitHub, abrí **Actions** > **image-scan**.
2. Abrí la última corrida.
3. Leé el resumen de la corrida: tiene los valores de la tabla de esta página.
4. Para ver cada vulnerabilidad, bajá el artefacto `trivy-<tag>` y abrí `trivy-<tag>.txt`.

Una corrida en rojo dice que hay al menos una vulnerabilidad HIGH o CRITICAL con versión corregida. Para corregirla, actualizá la imagen base o la dependencia de Go y publicá una versión nueva.

Una corrida en verde puede tener HIGH o CRITICAL sin versión corregida. La tabla los cuenta igual.

## Quién actualiza la tabla

La persona que crea el tag `v*` de una versión actualiza la tabla en el mismo release:

1. Esperá a que el job "Publish image and chart" de `build-and-publish` termine.
2. Corré `image-scan` a mano con el tag nuevo.
3. Copiá a la tabla el tag, la fecha y el resultado del resumen de la corrida.
4. Copiá el digest, la imagen base y su digest del resumen de la corrida. La imagen base está en la última línea `FROM`.
5. Abrí un pull request con el cambio de esta página.

Si el scan semanal de una versión ya publicada cambia el resultado, actualizá la fecha y el resultado de la tabla con un pull request.
