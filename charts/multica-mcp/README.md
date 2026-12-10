# Chart `multica-mcp`

Chart de Helm del servidor MCP remoto para Multica. La configuración, las claves, la base de datos y el Ingress están en [`docs/deploy.md`](../../docs/deploy.md). La migración desde el chart `0.2.0` está en [`docs/deploy.md`, sección 8](../../docs/deploy.md#8-migrar-desde-el-chart-020). El rollback está en la [sección 9](../../docs/deploy.md#9-volver-a-una-versión-anterior-rollback). El Ingress exige TLS: ver la [sección 3.8](../../docs/deploy.md#38-ingress-ingress-nginx).

## Origen

El chart sale del starter `multiple-containers` de [Mikroways/mw-helm-starter](https://github.com/Mikroways/mw-helm-starter), commit `916cc8ebe2e53d16765bec968f6320848c43ccd6`:

```bash
cd "$(mktemp -d)"
git clone https://github.com/Mikroways/mw-helm-starter.git
git -C mw-helm-starter checkout 916cc8ebe2e53d16765bec968f6320848c43ccd6
helm create multica-mcp -p "$PWD/mw-helm-starter/multiple-containers"
```

Compará `multica-mcp/` con `charts/multica-mcp/` y aplicá los cambios de la tabla siguiente.

| Workload | Clave de `values.yaml` |
|---|---|
| Servidor (`Deployment`) | `containers.app` |
| Job de limpieza (`CronJob`) | `cronjobs.cleanup` |

## Cambios sobre el starter

Para actualizar el chart con una versión nueva del starter, aplicá estos cambios otra vez.

| Archivo | Cambio | Motivo |
|---|---|---|
| `templates/_container.tpl` | Clave `extraEnv`: lista YAML de variables, con `tpl`. | El starter no tiene `valueFrom`. Las credenciales de db-operator llegan con `secretKeyRef` y `configMapKeyRef`. |
| `templates/deployment.yaml`, `cronjob.yaml`, `job.yaml`, `extra_deployment.yaml` | `extraVolumes` pasa por `tpl`. | El nombre del Secret de claves y del ConfigMap del CA de RDS sale de los values. |
| `templates/cronjob.yaml`, `job.yaml` | Labels `name`, `instance` y `component` en el pod. | La NetworkPolicy selecciona el pod del job de limpieza. El `component` es distinto del selector del Service. |
| `templates/deployment.yaml` | Anotación `checksum/keys` con `keys.create: true`. | Un cambio de las claves reinicia el servidor. |
| `templates/cronjob.yaml` | Clave `activeDeadlineSeconds` en el Job. | Con `concurrencyPolicy: Forbid`, un Job colgado bloquea las corridas siguientes. |
| `templates/tests/test-connection.yaml` | Borrado. | Pide `GET /` al puerto `8080`. El servidor no responde `200` en esa ruta. |
| `templates/NOTES.txt` | Reescrito. | Dice dónde está el endpoint MCP y qué rutas quedan en el puerto interno. |
| `Chart.yaml` | `name`, `description`, `version`, `appVersion`, `home`, `sources` y el comentario con el commit del starter. | Datos de multica-mcp. |
| `.helmignore` | Agrega `tests/`. | Los tests de `helm-unittest` no van en el paquete. |
| `values.yaml` | Valores de multica-mcp en las claves del starter: `containers.app` (imagen, `config.env`, `extraEnv`, puertos, probes, `extraVolumeMounts`, `resources`), `cronjobs.cleanup`, `extraVolumes`, `service.ports`, `ingress.hosts`, `httpRoute.rules`. Se quita el sidecar `nginx`. Claves propias: `keys`, `database`, `networkPolicy` y `metrics`. | El starter trae valores de ejemplo. |
| `tests/` | Reemplazado por los tests de este chart. | Los tests del starter usan sus propios values (sidecar nginx). |
| `README.md` | Reemplazado por este archivo. | — |

Templates propios (no son del starter): `_multica.tpl`, `validate.yaml`, `database.yaml`, `secret-keys.yaml`, `networkpolicy.yaml` y `servicemonitor.yaml`.

### Límite conocido del starter

`config.env` y `config.secretEnv` no aceptan expresiones con `.Values`. `templates/configmap.yaml` y `templates/secret.yaml` llaman a `tpl` con el contenedor como contexto, no con la raíz del chart. Por eso `PGSSLROOTCERT` usa una ruta fija (`/etc/multica-mcp/db-ca/rds-ca.pem`).

## Tests

```bash
helm plugin install https://github.com/helm-unittest/helm-unittest.git --version v1.3.0
helm unittest charts/multica-mcp
```

Los tests están en `tests/`. `.helmignore` los deja fuera del paquete.
