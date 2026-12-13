# Equipo 6: `6_Filtro_de_Riesgo` (Compuerta Híbrida de Despliegue / HITL)

Compuerta final de la tubería. Recibe una tarea aprobada por
[`5_Cycle_Approver`](../5_Cycle_Approver/README.md) y decide la ruta de
integración:

| Ruta | Cuándo | Integración |
| :--- | :--- | :--- |
| `FAST_TRACK` | Ninguna regla exige revisión humana | Directa (merge de la rama) |
| `HITL` | Algún motivo bloqueante o una petición de revisión del agente | PR + `gate approve` de una persona |

**Estado:** v1 operativa (reglas deterministas, evaluación asistida, aprobación humana y estado).

## Nivel por ruta y límites de la vía rápida

El gate usa el nivel máximo de los archivos cambiados. Los patrones de
`levels` en `.blackfactory.json` se leen del commit base. Si el archivo falta,
el nivel es B. Si la configuración es ilegible o inválida, la evaluación se detiene.

| Nivel | Regla |
| :---: | :--- |
| A | Admite hasta 40 archivos (`MaxFastFilesA`) y 200 KiB de diff (`MaxFastDiffBytesA`) si ninguna otra regla exige HITL. |
| B | Admite hasta 20 archivos y 100 KiB de diff con las mismas reglas. |
| C | Exige HITL incluso sin señales. El motivo enumera los archivos de nivel C. |
| D | Solo el autor puede cambiar esos archivos con un commit manual. La evaluación devuelve error antes de escribir `gate.json` y la tarea no se puede aprobar ni integrar. |

## Motivos de revisión humana

- Motivos duros del nivel de riesgo 2 del paquete de `4_Revisores` (autenticación, sesiones,
  cripto, migraciones, dependencias, CI/infraestructura, instrucciones del
  arnés de agentes…), por ruta o por **operaciones sensibles en las líneas
  añadidas** (la misma clasificación, recalculada).
- Zonas de riesgo de `0_Brain` (`wiki/risk_zones.md`) tocadas por el diff.
- Un aviso G4 fuera de pruebas o en un archivo de nivel C.
- Base de datos o esquemas (G3): `.sql`, `.sqlite`, `.db`, `.ddl`, carpetas
  `migrations/`, `schema/`, `seeds/`, `db/`, `database/`, `prisma/`, `alembic/`.
- `covers_paths` ampliado después de `build task` (se compara con el que
  guardó `build.json`), o archivos fuera del alcance actual si se redujo.
- Archivos fuera de `covers_paths` del documento aprobado, o un documento sin
  alcance acotado (vacío, o un patrón de solo comodines: `*`, `**`, `**/*`…).
- Cambio que supera el límite de archivos o de bytes de su nivel, o diff truncado.

Los mismos límites se aplican a FTD y ASDD. Por ejemplo, un FTD que cambia
30 archivos de nivel B requiere HITL por tamaño.

### Notas del filtro (no bloquean)

`gate check` y `gate.md` muestran aquí los motivos blandos del paquete, que
también se guardan en `gate.json` como `soft_notes`. En archivos A o B, son
blandas las señales añadidas en pruebas y las de idempotencia o deduplicación
añadidas en cualquier archivo. El recuento G4 aparece como nota cuando todos
sus avisos están en pruebas A o B. Una señal eliminada exige HITL incluso en
pruebas. Si hay motivos duros y blandos, la ruta es HITL y las notas siguen
visibles. El panel de revisores sigue evaluando todos los motivos.

## Evaluación asistida

El agente puede añadir motivos con `gate check --hitl "motivo"` (repetible).
Solo sirve para **subir** a `HITL`, nunca para bajarlo, y los motivos se
conservan en las comprobaciones siguientes de la tarea.

## Garantías

- `gate check` exige que `approver.Verify` confirme un `APPROVE` vigente de
  `5_Cycle_Approver`. Si el código cambió, no hay decisión que valga.
- No se fía de `review/packet.json`: recalcula el paquete desde git y la
  bóveda (`reviewers.Compute`). Si no coincide (código, zonas de riesgo nuevas
  o archivo editado), falla y hay que repetir la revisión.
- `gate status` recalcula la ruta y falla si `gate.json` no coincide con el
  estado actual (por ejemplo, si se editó a mano).
- La aprobación humana queda ligada al commit, a los cambios sin commitear, al
  ciclo y a los motivos que vio la persona: un cambio de código o un motivo
  nuevo (por ejemplo, otro `--hitl`) la invalida. Si el estado cambia mientras
  la persona confirma, `gate approve` no registra nada y pide repetir.
- `gate approve` exige una terminal interactiva y escribir «aprobar». Es una
  barrera contra la aprobación accidental de un agente, no un control de
  seguridad: un proceso con una pseudoterminal podría simularla. Los archivos
  de la carpeta de la tarea tampoco están protegidos contra quien tenga
  acceso de escritura: el FTD puede ampliar su `covers_paths` porque no tiene
  `approval_hash`, y borrar `gate/gate.json` descarta los motivos `--hitl`
  anteriores (un `gate.json` ilegible sí bloquea). La aprobación real es la
  del PR.
- El motor no abre PRs. La integración local la hace `gate integrate`, que
  solo actúa con `gate status` en `0`.

## Integración (`gate integrate`)

Todo commit que `gate integrate` crea en el destino (el squash por defecto o el
merge de `--keep-history`) termina con el trailer git `Work-Item: WI-…`, leído
del campo `work_item` del documento de la tarea (FTD, spec o plan). Si falta o
no es un id `WI-…` válido, no se integra. Para rastrear qué tarea introdujo un
cambio: `git log --format='%h %(trailers:key=Work-Item,valueonly)'`.

Dos tareas pueden pasar por separado y romper la rama destino al juntarse.
`gate integrate <dir-tarea> --target main [--test "cmd"]... [--apply]`:

1. Exige `gate status` despejado (vía rápida o `HITL` aprobado) y el worktree
   de la tarea limpio.
2. En un **worktree temporal** parte de la rama destino y fusiona el commit
   revisado (`merge --no-ff`). El worktree revisado no se toca. El commit de
   prueba queda en `refs/blackfactory/integration/<slug>`.
3. **Conflicto:** se aborta y se indica que una persona debe resolverlo en la
   rama de la tarea y repetir la tubería desde `build reverify`.
4. **Contenido revisado modificado:** si la rama destino avanzó y cambió
   archivos que la tarea también cambió, se listan, y hay que fusionar la
   rama destino en la tarea, ejecutar `build reverify` y repetir `review
   packet`, el panel, `cycle decide` y `gate check`.
5. Sobre el resultado de la fusión ejecuta los comandos de verificación de la
   tarea y las pruebas del proyecto (`--test`, repetible). **Hace falta al
   menos un `--test`:** las comprobaciones de la tarea no cubren lo que ya
   integraron otras tareas.
6. Con `--apply`, y solo si no hay conflicto ni re-revisión y todo sale en
   `0`, vuelve a comprobar el filtro (debe seguir despejado y sin cambios
   respecto al inicio) y avanza la rama destino al commit de integración. Es atómico: si la
   rama destino se movió entretanto, no hace nada. Si está activa en un
   worktree, exige que esté limpio y avanza con `merge --ff-only`. Límite
   conocido: si alguien activa la rama destino en un worktree justo entre la
   comprobación y el `update-ref`, ese worktree queda desincronizado.

Escribe `gate/integration.json` y `gate/integration.md` (qué se comprobó y qué
hay que repetir); cualquier error también queda en el informe. Una
interrupción (Ctrl+C) elimina el worktree temporal, y cada ejecución limpia
los restos de las anteriores (`git worktree prune`). Códigos de salida: `0` lista o integrada, `5` filtro sin
despejar, `6` requiere acción (conflicto, re-revisión o comprobaciones
fallidas), `1` error.

## Archivos que escribe (`<dir-tarea>/gate/`)

- `gate.json` y `gate.md`: ruta, motivos y estado del código comprobado.
- `approval.json`: la aprobación humana (solo en `HITL`).

## Compilación y uso

```bash
cd 6_Filtro_de_Riesgo/engine
export CGO_ENABLED=0
go vet ./... && go test -count=1 ./...
go build -o ../gate ./cmd/gate      # Windows: go build -o ..\gate.exe .\cmd\gate

cd ../..
6_Filtro_de_Riesgo/gate check GengiSWAP/gengis_task/<slug> [--hitl "motivo"]
6_Filtro_de_Riesgo/gate approve GengiSWAP/gengis_task/<slug> --by "<tu nombre>"   # sustituye <tu nombre> por tu nombre real
6_Filtro_de_Riesgo/gate status GengiSWAP/gengis_task/<slug>
6_Filtro_de_Riesgo/gate integrate GengiSWAP/gengis_task/<slug> --target main --test "go test ./..." [--apply]
```

`gate approve` quita los espacios de los extremos de `--by` y rechaza las
firmas vacías y las firmas de ejemplo. Esto incluye cualquier texto que
empiece por `<` y termine por `>`, así como `…`, `...`, `nombre`, `tu nombre`
y `persona`, sin distinguir mayúsculas de minúsculas.

Códigos de salida: `0` vía rápida o `HITL` aprobado, `5` `HITL` pendiente,
`1` error (o comprobación que ya no vale), `2` uso incorrecto.
