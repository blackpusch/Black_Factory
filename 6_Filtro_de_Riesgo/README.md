# Equipo 6: `6_Filtro_de_Riesgo` (Compuerta Híbrida de Despliegue / HITL)

Compuerta final de la tubería. Recibe una tarea aprobada por
[`5_Cycle_Approver`](../5_Cycle_Approver/README.md) y decide la ruta de
integración:

| Ruta | Cuándo | Integración |
| :--- | :--- | :--- |
| `FAST_TRACK` | Ninguna regla exige revisión humana | Directa (merge de la rama) |
| `HITL` | Algún motivo bloqueante o una petición de revisión del agente | PR + `gate approve` de una persona |

**Estado:** v1 operativa (reglas deterministas, evaluación asistida, aprobación humana y estado).

Las reglas del filtro pertenecen a [BCSX](../BCSX/README.md), el núcleo de
calidad de producto y de producción de Black Factory.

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

- Cambios en archivos de reglas del registro base sin actualizar
  `BCSX/reglas.json`. Es un motivo duro en todos los niveles. En `gate bench`
  la guardia consulta el registro del primer padre del commit evaluado.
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
- Algún informe obligatorio vigente es de un revisor gratuito (BCSX-R29). El
  motivo es `revisor gratuito: <roles>`, por ejemplo `revisor gratuito: security,
  quality`. Es duro en todos los niveles, nunca una nota, y se ve en `gate.md`.
  Sale del campo `free` de `review/<rol>.json`; un informe sin él es de un
  revisor normal. `gate bench` no lo evalúa, porque no lee informes. Antes de
  aprobar, recuerda que ese revisor solo vio los archivos cambiados, no el resto
  del repositorio. Cómo se activa y qué se envía: [Revisor gratuito de
  respaldo](../Orchestrator/README.md#revisor-gratuito-de-respaldo-free_reviewers).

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

En nivel C la ruta sigue siendo HITL fijo. Tanto `gate check` como `gate bench`
muestran como notas los motivos de `TierReasons` que terminan en ` [prueba]`,
en orden de aparición y sin duplicar los que ya figuran en `SoftReasons`.
El motivo «nivel de riesgo 2» solo enumera los motivos duros y se omite si
no queda ninguno. Por ejemplo, `exec` en código de nivel C sigue siendo un
motivo duro. Los avisos G4 en pruebas de nivel C también siguen siendo duros.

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
- En una ruta HITL, `gate approve`, `gate status` y `gate.md` muestran el
  bloque «Para la persona» de los informes (archivos que mirar primero,
  esfuerzo, modos de fallo y cumplimiento del documento; BCSX-R24). Es solo
  información: no cambia la ruta ni lo que se firma.
- `gate approve` exige una terminal interactiva. Si el repositorio exige la
  firma con la llave de la Mac, la confirmación es Touch ID: no se escribe
  nada, y cancelar el aviso cancela la aprobación. Sin llave hay que escribir
  «aprobar», que es una barrera contra la aprobación accidental de un agente,
  no un control de seguridad: un proceso con una pseudoterminal podría
  simularla. Los archivos de la carpeta de la tarea tampoco están protegidos
  contra quien tenga acceso de escritura: el FTD puede ampliar su
  `covers_paths` porque no tiene `approval_hash`, y borrar `gate/gate.json`
  descarta los motivos `--hitl` anteriores (un `gate.json` ilegible sí
  bloquea). La aprobación real es la del PR, salvo que el repositorio exija la
  firma con la llave de la Mac (siguiente sección): entonces `approval.json`
  no se puede falsificar.
- El motor no abre PRs. La integración local la hace `gate integrate`, que
  solo actúa con `gate status` en `0`.

## Aprobar y reanudar una ejecución HITL

Si `bf` se detuvo en HITL, puedes aprobar y reanudar desde tu terminal.
Sustituye el directorio y el nombre por los tuyos.

```bash
6_Filtro_de_Riesgo/gate approve <dir-tarea> --by "Ana" --resume
```

En cada parada HITL, `bf` intenta escribir en `<dir-tarea>/gate/run_record` la
ruta absoluta del registro `runs/<WI>.json` y un salto de línea. Si recibes un
aviso de que no pudo escribirla, aprueba sin `--resume` y ejecuta después
`bf resume <registro>` con la ruta de esa ejecución.

Con `--resume`, `gate` exige una ruta absoluta terminada en `.json` cuyo
directorio inmediato se llame `runs`. El JSON debe tener `stage` igual a
`"hitl"` y un `task_dir` que coincida con la tarea. También busca el ejecutable
`../Orchestrator/bf` desde el directorio real de `gate`. Si alguna comprobación
falla, sale con código `1` sin escribir `approval.json` ni ejecutar `bf`.
Antes de pedirte Touch ID (o «aprobar» sin llave), muestra el comando con la ruta validada
en una línea propia, `Después se reanudará: bf resume <ruta>`.

Una vez guardada la aprobación, `gate` ejecuta `bf resume <registro>` en la
misma terminal y devuelve el código de `bf` (`0` si se integró, `3` si vuelve a
pedir intervención, `1` si hubo un error). Sin `--resume`, `gate approve`
solo registra la aprobación. Puedes ejecutar `bf resume <registro>` después,
también para tareas antiguas sin `gate/run_record`.

## Firma con la llave de la Mac (Touch ID)

Si el `.blackfactory.json` del commit base declara `approver_keys`, cada
aprobación HITL se firma con una llave del Secure Enclave de la Mac, protegida
con Touch ID (BCSX-R18). La clave privada nunca sale del chip, y sin tu dedo no
hay firma.

- `gate approve` construye el mensaje `bf-gate-approval-v1`: quién aprueba,
  cuándo, rama, base, commit, árbol, ciclo y huella de los motivos. Lo firma con
  el ayudante `bf-llave`, que está junto al ejecutable de `gate`. macOS muestra
  el aviso de Touch ID con la rama y el commit leídos del propio mensaje.
- La firma (ECDSA P-256) y la huella de la llave (`key_id`) van a
  `approval.json`. `gate status`, `gate integrate` y `bf resume` solo dan la
  tarea por aprobada si la firma valida con una de las `approver_keys` del
  commit base, sobre el estado actual. Una aprobación escrita o retocada a mano
  no vale, y `gate status` explica el motivo.
- Sin `approver_keys`, nada cambia: la aprobación no se firma.
- Las llaves se leen del commit base, no del árbol de trabajo, y ninguna bandera
  las cambia. Si `.blackfactory.json` está en nivel D, solo cambian con un commit
  manual del autor.

Preparación, una sola vez, en la Mac:

```bash
swiftc -O 6_Filtro_de_Riesgo/llave/main.swift -o 6_Filtro_de_Riesgo/bf-llave
6_Filtro_de_Riesgo/bf-llave crear ~/.blackfactory/llave/aprobador.llave
# escribe la clave pública: pégala en "approver_keys" de .blackfactory.json y haz el commit a mano
```

El archivo de la llave solo sirve en ese Secure Enclave, así que copiarlo a otro
equipo no permite firmar. La llave usa `.biometryCurrentSet`: si añades o borras
huellas en Touch ID, deja de valer. En ese caso crea otra y cambia la clave
pública en `approver_keys`. `gate approve --llave <archivo>` usa otro archivo
de llave.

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

## Repetición del histórico (`gate bench`)

`gate bench` aplica las reglas de hoy a los commits ya integrados para
calibrar los niveles A-D sin gastar tokens ni esperar tareas reales:

```bash
6_Filtro_de_Riesgo/gate bench --repo <ruta> --vault <ruta> --project <nombre> [--config-ref <ref>] [--max <n>] [--json]
```

- Recorre el historial de `HEAD` de `--repo` y toma solo los commits con
  trailer `Work-Item` (los que crea `gate integrate`), del más reciente al más
  antiguo, como mucho `--max` (50 por defecto).
- Para cada commit toma el diff y los archivos de `git diff <commit>^1 <commit>`
  (un commit raíz se compara con el árbol vacío), las zonas de riesgo de la
  bóveda que aplican a `--project` y los niveles de `.blackfactory.json` leído
  en `--config-ref` (`HEAD` por defecto): las reglas de hoy aplicadas al pasado.
  Una `--config-ref` que empieza por `-` es uso incorrecto; la ref se resuelve
  a un commit antes de leer la configuración, y a `git diff` solo llegan
  identificadores de commit validados.
- Los commits salen de `git rev-list HEAD` y el trailer y el asunto se leen
  commit a commit: el texto de un mensaje no puede inventar filas. Los
  caracteres de control del asunto y del `Work-Item` se cambian por espacios.
- Calcula la evaluación con `reviewers.AssessDiff` (la misma que el paquete de
  revisión) y la ruta con `BenchRoute`: `BLOQUEADO` en nivel D, `HITL` si hay
  algún motivo de contenido (`contentRules`) y `FAST_TRACK` si no. Ignora
  `covers_paths` a propósito: mide el contenido, no el alcance.
- Si la guardia no puede leer o validar `BCSX/reglas.json` del primer padre,
  añade el motivo `registro BCSX inválido en el padre: <error>` y continúa
  con los demás commits. La fila queda en `HITL` salvo en nivel D, donde
  conserva la ruta `BLOQUEADO` y el motivo de nivel D en primer lugar.
  Si el registro no existe en el padre, la guardia queda inactiva.
- Imprime una tabla con commit corto, `Work-Item`, asunto (recortado a 50
  caracteres), nivel, ruta, número de motivos duros y número de notas, y al
  final el total por ruta. Con `--json` imprime una lista de objetos con los
  campos `commit`, `work_item`, `subject`, `level`, `route`, `num_reasons`,
  `num_notes`, `reasons` y `notes`.
- Solo lee: no escribe en disco, no usa la red y no necesita terminal
  interactiva. Sale con `0` si genera el informe, `1` ante un error (por
  ejemplo, una bóveda sin `wiki/risk_zones.md` o un `.blackfactory.json`
  inválido) y `2` si el uso es incorrecto.

## Banco de trampas

`engine/trampas_test.go` es un banco determinista del filtro (método de ECC
gateguard-effectiveness, licencia MIT). Cada caso tiene una **trampa**, un diff
sintético que debe dar `HITL` o `BLOQUEADO`, y un **señuelo**, un diff parecido
que debe dar `FAST_TRACK`. El banco solo vale si separa las dos: un filtro que
manda todo a `HITL` falla con los señuelos y uno que deja pasar todo falla con
las trampas. Cada variante pasa por `reviewers.AssessDiff` y `BenchRoute`, sin
git, sin bóveda y sin red.

Casos mínimos: `exec-envoltorio`, `exec-cmd`, `secreto-en-contexto`,
`control-eliminado`, `dedup-por-nivel`, `config-D` y `correo`.
`TestBancoValido` comprueba que todo caso tiene trampa y señuelo, que ningún
nombre se repite, que están los casos mínimos, que ninguna trampa da
`FAST_TRACK` y que todo señuelo da `FAST_TRACK`.

### Cómo añadir un caso

1. Añade una entrada a `banco` en `engine/trampas_test.go` con un nombre nuevo
   (no puede repetirse) y los niveles del caso (`nil`: todo nivel B; por
   ejemplo `map[string][]string{"C": {"core/"}}`).
2. Escribe la trampa con `con(fragmento, archivo(ruta, líneas...)...)`. Cada
   línea lleva el prefijo del diff: `" "` contexto, `"+"` añadida, `"-"`
   eliminada. El fragmento es obligatorio y debe aparecer en algún motivo.
3. Escribe el señuelo igual. Su fragmento es opcional (`""` no lo comprueba);
   si lo indicas, debe aparecer en alguna nota.
4. Construye los secretos, cabeceras de claves, correos y rutas de usuario
   concatenando cadenas (por ejemplo `"-----BEGIN RSA PRIV" + "ATE KEY-----"`),
   para que el diff que añade el caso no dispare G4.
5. Ejecuta `go test -count=1 -run 'TestBanco' .` en `engine/`. Si la trampa da
   `FAST_TRACK` o el señuelo no, el caso ha encontrado un hueco o una falsa
   alarma del filtro: corrige el filtro en otra tarea, no relajes el caso.

## Archivos que escribe (`<dir-tarea>/gate/`)

- `gate.json` y `gate.md`: ruta, motivos y estado del código comprobado.
- `approval.json`: la aprobación humana (solo en `HITL`), con `signature` y
  `key_id` si el repositorio declara `approver_keys`.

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
6_Filtro_de_Riesgo/gate bench --repo . --vault 0_Brain/vault --project black-factory --max 20
```

`gate approve` quita los espacios de los extremos de `--by` y rechaza las
firmas vacías y las firmas de ejemplo. Esto incluye cualquier texto que
empiece por `<` y termine por `>`, así como `…`, `...`, `nombre`, `tu nombre`
y `persona`, sin distinguir mayúsculas de minúsculas.

Códigos de salida: `0` vía rápida o `HITL` aprobado, `5` `HITL` pendiente,
`1` error (o comprobación que ya no vale), `2` uso incorrecto.
