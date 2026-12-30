# Equipo 4: `4_Revisores` (Revisión Especializada en Contexto Limpio)

Revisa cada entrega de [`3_Builder`](../3_Builder/README.md) con **revisores
sin contexto previo**. Cada uno es un subagente nuevo que solo recibe el
paquete de revisión y su prompt. Los revisores obligatorios dependen del
**nivel de riesgo** del diff, al estilo `rsc-harness`.

Las reglas de clasificación del riesgo y de selección de revisores pertenecen
a [BCSX](../BCSX/README.md). El paquete incluye en `bcsx_guard` los archivos
de regla modificados sin actualizar el registro del núcleo. La guardia usa
el registro del commit base de la tarea.

**Estado:** v1 operativa (paquete, nivel de riesgo, validación de informes y
estado del panel).

## Estructura

```text
4_Revisores/
├── README.md
├── reviewers/                     (prompts agnósticos de herramienta)
│   ├── _formato.md                (contrato binario: [✅ LGTM] o solo hallazgos [P0–P3])
│   ├── security.md · quality.md · ux.md · ui.md
├── skills/review-panel/SKILL.md   (cómo lanzar el panel con subagentes sin contexto)
├── engine/                        (módulo Go blackfactory/reviewers)
│   ├── packet.go   (review packet: diff, evidencia, zonas de riesgo, nivel y revisores)
│   ├── iris.go     (medición óptica de capturas de la tarea y pantallas maestras)
│   ├── iris_visual.go (lámina de piezas e imagen de control)
│   ├── submit.go   (review submit / status: validación de informes y estado del panel)
│   └── cmd/review/ (CLI)
└── review                         (binario local; review.exe en Windows; ignorado por .gitignore)
```

## Nivel de riesgo y revisores obligatorios

| Nivel | Cuándo | Revisores |
| :---: | :--- | :--- |
| 0 | Sin cambios, o solo documentación (`.md`, `.markdown`, `.rst`, `.adoc`) | ninguno |
| 1 | Código ordinario (incluidos `.txt`, `CMakeLists.txt`, `docs/conf.py`…) | `quality` |
| 2 | Zona de riesgo de 0_Brain; rutas sensibles en cualquier parte del nombre (auth/oauth, contraseñas, jwt, cripto, csrf, permisos, sesiones, secretos, tokens, billing, migraciones, alembic, Docker, CI, infraestructura); manifiestos de dependencias; instrucciones o configuración del arnés de agentes (`CLAUDE.md`, `AGENTS.md`, `SKILL.md`, `skills/`, `.claude/`…); posibles secretos en el diff (G4); **operaciones sensibles en las líneas añadidas**, aunque la ruta sea inocua | `security` y `quality` |

### Señales por contenido

Además de las rutas, `review packet` recorre las líneas añadidas y eliminadas
del diff (incluidos los archivos nuevos y borrados, salvo documentación) y
busca operaciones sensibles con patrones fijos: sesiones y cookies, secretos (variables de
entorno de secretos, gestores de secretos, claves de API), hash de
contraseñas, autenticación y tokens, pagos, cambios de esquema (SQL y ORM:
`create_table`, `createTable`, `mongoose.Schema`, `@Entity`, modelos Prisma…),
criptografía, ejecución de comandos o código, control de acceso, y CORS o
CSRF. Por ejemplo,
`res.cookie('sid', …)` en `src/app.js` sube el cambio a nivel 2. Dentro de un
mismo hunk, una línea no dispara señal si solo cambian espacios o tabuladores,
como cuando `gofmt` realinea `mu sync.Mutex`.
Eliminar la línea con la operación sensible o cambiar cualquier carácter
distinto de un espacio o tabulador sí dispara una señal. Cada señal
queda en el paquete con su tipo, `archivo:línea` y el texto de la línea, y el
motivo del nivel la cita. El texto guardado oculta literales y claves con
formato conocido. Se guardan como máximo 3 señales por tipo y archivo (200 en
total); si se recorta, el paquete lo dice. Los patrones son deliberadamente
amplios: un falso positivo cuesta una revisión de seguridad, no un fallo.

La señal «ejecución de comandos o código» cubre, además de `eval(`,
`child_process`, `subprocess.`, `os.system(` y similares, cualquier mención de
`exec.Command`, `exec.CommandContext` o `exec.LookPath`, sea una llamada
(`exec.CommandContext(ctx, …)`) o una referencia sin llamada
(`var f = exec.CommandContext`). También cubre el literal `"os/exec"` con
comillas en cualquier posición de la línea (`import "os/exec"`, con o sin alias,
`import ("os/exec")` o `"os/exec" /* nota */`; `"os/execx"` no cuenta), la
instanciación directa `&exec.Cmd{…}`, `syscall.Exec`, `syscall.ForkExec` y
`os.StartProcess`. Así,
un envoltorio nuevo que lanza procesos se detecta donde se define. Las llamadas
a envoltorios que ya existen en el repositorio no se detectan.

**Pruebas (`IsTestPath`, `InTest`).** `IsTestPath(ruta)` dice si un archivo es
una prueba: termina en `_test.go`, `_test.py`, `.test.<ext>` o `.spec.<ext>`
(`js`, `jsx`, `ts`, `tsx`, `mjs`, `cjs`), su nombre empieza por `test_` y
termina en `.py`, o alguna de sus carpetas se llama `testdata`, `fixtures`,
`fixture`, `tests`, `test` o `__tests__`. Nada más cuenta como prueba. Cada
señal lleva `in_test` (`InTest`). Cuando es verdadero, su motivo y su línea en
`packet.md` terminan en ` [prueba]`. Es solo una anotación: no cambia el nivel,
los revisores obligatorios ni los límites. Sí decide qué motivos son blandos en
la ruta del gate (ver `SoftReasons`).

### Avisos G4 por archivo (`G4Hits`)

G4 se aplica línea a línea al diff (`ScanG4Diff`, sobre las reglas de
`bfcore.ScanG4All`). Las líneas añadidas y las de contexto se sitúan con la
ruta y la línea nuevas, y las eliminadas con la ruta y la línea de la versión
anterior. El contexto también se escanea: un secreto que llega al fusionar la
rama destino solo aparece como contexto y debe seguir llevando a HITL. Las
cabeceras del diff (`diff --git`, `---`, `+++`, `index`, `@@`…) no se escanean.
La documentación sí se escanea: G4 se aplica a todo.

`packet.json` guarda cada aviso en `g4_hits` (`G4Hits`: `file`, `line`,
`message`, `in_test`). `g4_warnings` (`G4Warnings`) se conserva por
compatibilidad y se construye a partir de `G4Hits` con el formato
`<archivo>:<linea>: <mensaje>`, más ` [prueba]` si el aviso está en una prueba.
El motivo G4 del nivel sigue contando avisos. `packet.md` muestra ` [prueba]`
junto a cada señal y a cada aviso G4 en pruebas. 6_Filtro_de_Riesgo compara
`G4Hits` al comprobar que `packet.json` corresponde al estado real.

Si el diff toca la interfaz y el nivel es 1 o 2, se añaden `ux` y `ui`.
Además de las rutas web y las plantillas, cuentan las escenas y los shaders
de Godot (`.tscn`, `.gdshader`) y las carpetas `scenes/` y `ui/` a cualquier
profundidad. Por ejemplo, `game/ui/menu.gd` activa ambos revisores.

### Medición óptica IRIS

Para incluir una captura `iris-capture/1`, coloca `screen.png`, `tree.json`
y `meta.json` en `<tarea>/iris/`. Para varias capturas, usa una subcarpeta por
pantalla, por ejemplo `iris/inicio/` e `iris/menu/`. Sin `iris/`, el paquete
conserva su formato habitual.

`review packet` usa [IRIS/optics](../IRIS/README.md) sin red ni modelos.
En `packet.json`, `iris` contiene las mediciones por nombre de captura en
orden alfabético (`.` para la captura directa). La sección **Medición óptica
IRIS** de `packet.md` resume la tinta (`ink`), la retícula de 4 px lógicos
con tolerancia de 2 px (`grid`) y las proporciones (`phi`). Si la raíz del
commit `base_commit` contiene `visual_dna.json`, también compara la paleta,
los espaciados y los tamaños de letra (`dna`). Cambiar el archivo en la rama
de la tarea no cambia la referencia.

Las medidas son informativas. Una carpeta `iris/` vacía, una captura
incompleta o inválida o una huella de referencia inválida detienen la
generación del paquete. Usa archivos regulares, sin enlaces simbólicos.

#### Pantallas exigidas por el bloque `iris`

Si el `.blackfactory.json` del commit base declara el bloque `iris` (formato y
ejemplo en [Orchestrator](../Orchestrator/README.md#capturas-de-iris-en-cada-tarea-iris)),
las capturas dejan de ser opcionales para las pantallas que exige el cambio
(BCSX-R27). Ejemplo genérico:

```json
"iris": {
  "server": ["node", "muestra/servidor.js"],
  "ready": "/salud",
  "screens": [ { "name": "inicio", "path": "/", "files": ["web/inicio.html"] } ],
  "no_screen": [ { "files": ["web/correo/*.html"], "reason": "plantillas de correo" } ]
}
```

`IrisRequired(cfg, files)` es la única función que calcula, para los archivos
cambiados, las pantallas exigidas (algún archivo cumple `MatchCoverPath` con
sus `files`), los archivos de interfaz (`reUIFile`) sin pantalla y los eximidos
por `no_screen` con su motivo; si un archivo coincide con una pantalla y con
`no_screen`, manda la pantalla. La comparten `compute`, el Orquestador y el
carril corto. Al generar el paquete, `compute`:

- da el error `IRIS: interfaz sin pantalla declarada: <archivos>` si algún
  archivo de interfaz no tiene pantalla ni exención, aunque el paquete se
  genere a mano. Declara la pantalla o la exención en la rama base: la tarea
  usa la configuración de su commit base, así que hace falta una corrida nueva;
- con pantallas exigidas, exige `<tarea>/iris.json` del HEAD revisado con cada
  pantalla exigida, y comprueba las huellas SHA-256 de `screen.png`,
  `tree.json` y `meta.json` de **todas** las pantallas de `iris.json` (también
  las no exigidas). Además, `<tarea>/iris/` no puede tener ninguna captura
  (carpeta o captura directa) que `iris.json` no nombre: todo lo que el
  paquete mide y muestra queda verificado. Cada caso da su error, distinguible
  con `errors.Is`: falta el archivo (`ErrIrisManifestMissing`), otro commit
  (`ErrIrisManifestCommit`), una pantalla exigida que falta
  (`ErrIrisManifestScreen`), una huella distinta o un archivo que falta
  (`ErrIrisManifestHash`) y una captura no nombrada
  (`ErrIrisManifestUnnamed`). Las capturas las hace el Orquestador; si falló, el mensaje fue
  `IRIS: no se pudo capturar la pantalla <name>: <motivo>`: corrige la causa y
  reanuda con `bf resume`;
- guarda en `packet.json` `iris_commit` e `iris_exempt`, y en la sección IRIS
  de `packet.md` la ruta absoluta de cada `screen.png`, el commit capturado y
  cada archivo eximido con su motivo literal.

Cada medición incluye `screen_sha256`: cambiar solo la imagen cambia el
identificador del paquete y caducan los informes. Como `6_Filtro_de_Riesgo`
recalcula con `Compute`, tampoco deja pasar esos casos. Sin pantallas exigidas,
`<tarea>/iris/` se trata como arriba: las capturas puestas a mano se miden sin
`iris.json` y sin comprobar huellas ni nombres.

El servidor de muestra que arranca el Orquestador escucha solo en `127.0.0.1`,
en el puerto de `IRIS_PORT`, con datos inventados, sin base de datos real, sin
escribir en el repositorio y sin separar a sus hijos de su grupo de procesos;
en Windows la parada de los hijos tiene un límite (ver
[Orchestrator](../Orchestrator/README.md#capturas-de-iris-en-cada-tarea-iris)).
**Antes de activar el bloque**, declara todas las pantallas que el proyecto ya
usa (o exímelas en `no_screen`): si no, cada paquete que toque esos archivos
dará error.

#### Revisores que ven la captura (BCSX-R28)

Con pantallas exigidas, `ui` y `ux` reciben imágenes además del paquete; los
demás revisores, no. **Las imágenes se envían a los proveedores de los modelos:
las capturas y las maestras solo deben contener datos inventados.**

- **Lámina de piezas** (`review/laminas/<name>/lamina.png`): cada nodo `image`,
  `graphic` y `button`, recortado con 4 px lógicos de margen y ampliado sin
  suavizar, en una cuadrícula en el orden de `order`, hasta 40 por captura.
  `packet.md` lista fila, columna, `id` y caja de cada pieza y cuántas quedaron
  fuera.
- **Casi-alineaciones:** `packet.md` lista los dos nodos, el borde o centro y la
  diferencia en px lógicos, de mayor a menor, hasta 30, y cuántas quedaron
  fuera.
- **Maestras** (`review/maestras/<nombre>/`): hasta dos por captura, copiadas de
  `iris_maestras/` del commit base; primero la del mismo nombre y después por
  orden alfabético. Una inválida detiene el paquete (`ErrIrisMasterInvalid`).
  Para aprobar una hace falta una tarea con revisión humana: los pasos están en
  [IRIS](../IRIS/README.md#pantallas-maestras-iris_maestras).
- **Imagen de control:** la genera `NewIrisControl` y la usa el
  [Orquestador](../Orchestrator/README.md#revisores-que-ven-la-captura) para
  comprobar que el revisor ve. No forma parte del paquete ni de su
  identificador.

El criterio está en la sección «Con captura de IRIS» de
[`ui.md`](reviewers/ui.md) (desalineación, iconos genéricos y falta de sincronía)
y, más breve, en la de [`ux.md`](reviewers/ux.md).

El identificador del paquete incluye las huellas de las láminas y de las
maestras, y `6_Filtro_de_Riesgo` las comprueba con `VerifyIrisReviewFiles`:
cambiar una después de la revisión invalida el paquete. El filtro exige revisión
humana si no hay ninguna maestra aprobada o si la tarea toca `iris_maestras/`.

### BASTION en el paquete de revisión

Si el `.blackfactory.json` del commit base declara `"bastion": true`,
`compute` ejecuta [BASTION en modo diferencial](../BASTION/README.md)
sobre los archivos cambiados. La comparación usa el `base_commit` original
de `build.json`, incluso cuando una fusión de la rama destino cambia la base
efectiva del diff.

Cada coincidencia de opengrep o trivy con la base aparece con
`[preexistente]` en `packet.md` y con `preexisting: true` y `grave: false`
en la lista `bastion` de `packet.json`. El filtro la muestra como nota.
Los hallazgos graves nuevos y todos los secretos de gitleaks llevan
`[grave]` y exigen HITL.

### Niveles por ruta A-D (`levels`, `Level`, `LevelFiles`)

`.blackfactory.json` puede declarar niveles de riesgo por ruta en `levels`:

```json
{ "levels": { "A": ["docs/**", "scripts/"], "C": ["src/billing/**"], "D": ["deploy/prod/**"] } }
```

Solo existen las claves `A`, `C` y `D`; `B` es el resto y no se declara. Los
patrones siguen la semántica de `covers_paths` (`bfcore.MatchCoverPath`). El
nivel de un archivo es el más severo de los patrones que lo cubren
(D > C > B > A); sin coincidencia, B (`ResolveLevel` en `engine/levels.go`).
`packet.json` guarda `level` (`Level`, el máximo de los archivos cambiados; `B`
si no hay archivos) y `level_files` (`LevelFiles`, los archivos de cada nivel
A, C y D).

**Fallo cerrado.** `compute` lee los niveles con
`bfcore.LoadProjectConfigFromGit(Worktree, Base)`: siempre desde el commit base
de la tarea, nunca desde el árbol de la tarea. Una tarea no puede rebajar su
propio nivel: un `.blackfactory.json` modificado en el worktree (con o sin
commit) no cambia el nivel, y la tarea sigue yendo a nivel 2 por la regla del
arnés. Sus niveles nuevos solo rigen cuando están en la base. Si el archivo de
la base no se puede leer o no es válido (JSON roto, clave distinta de A/C/D,
patrón vacío, patrón de todo el repo en A), `review packet` falla y la tarea
no avanza. Si no existe, todo es B.

**Nivel C.** `security` es revisor obligatorio aunque el nivel de riesgo sea
menor: `compute` lo añade a `Required` después de `classify`, que no cambia.
El gate (6_Filtro_de_Riesgo) lleva siempre el nivel C a HITL y nunca integra el
nivel D.

### Motivos blandos (`SoftReasons`)

`classify`, `Tier`, `TierReasons` y `Required` no cambian: el panel conserva
todo su rigor. `compute` calcula además `soft_reasons` (`SoftReasons`), el
subconjunto de `TierReasons` que **no bloquea la ruta del gate** (el gate los
muestra como notas):

- Un motivo de señal (uno por tipo, archivo y eliminación, como hoy) es blando
  si y solo si no es una señal eliminada (`Removed`), el archivo es de nivel A
  o B, y el archivo es una prueba (`IsTestPath`) o el tipo es «idempotencia o
  deduplicación».
- El motivo de recuento G4 es blando si y solo si todos los `G4Hits` tienen
  `InTest` y están en archivos de nivel A o B.
- Cualquier otro motivo (rutas sensibles, arnés, dependencias, zonas, otras
  señales, señales eliminadas) es duro.

### Cálculo puro del riesgo (`AssessDiff`)

`AssessDiff(diff, files, zones, levels)` (`engine/assess.go`) es la única
fuente de verdad del cálculo de riesgo. Recibe el diff unificado, los archivos
cambiados, las zonas de riesgo de 0_Brain que los tocan y la clave `levels` de
`.blackfactory.json` (`nil`: todo B), y devuelve un `Assessment` con `Tier`,
`TierReasons`, `UI`, `Required`, `Signals`, `SignalsCapped`, `G4Hits`,
`G4Warnings`, `Level`, `LevelFiles` y `SoftReasons`. Es pura: no lee git, la
bóveda ni el disco. Hace los pasos en el orden de siempre: `ScanG4Diff`
(`G4Warnings` se construye desde `G4Hits`), `ScanSignals`, `classify`,
`resolveLevels`, `softReasons` y, en nivel C o D, `requireSecurity`.

`compute` obtiene el diff, los archivos, las zonas y los niveles de la base de
la tarea, y llama a `AssessDiff`; su salida no cambia. Así otras herramientas
(el banco de trampas y `gate bench` de 6_Filtro_de_Riesgo) evalúan un diff
sintético o un commit pasado sin necesitar una tarea real.
`assess_test.go` comprueba que, para un diff con señales, G4, zona y niveles,
`AssessDiff` y `compute` dan lo mismo.

## Garantías del motor

- La base es el commit del que partió la rama del build (`base_commit`, que
  `build task` registra en `build.json`). No depende del repo principal: un
  merge posterior no vacía el diff.
- El paquete incluye el diff completo (sin detección de renombrados, de modo
  que cuentan el origen y el destino), el **contenido** de los archivos sin
  seguimiento (también en G4) y la evidencia de `gengis`. Las rutas se leen con
  `-z`, así que las que no son ASCII aparecen literales.
- **Contexto dinámico (distopia-core A):** en `packet.md`, cada hunk de un
  archivo versionado trae la función o el bloque que lo contiene completo
  (`git diff -W`). G4, las señales, el nivel y el tamaño siguen midiendo el
  diff plano; si el diff con contexto supera el límite, va el plano.
- `--vault` es obligatorio y la bóveda debe tener `wiki/risk_zones.md`.
- Un diff de más de 400 KB no se incluye en `packet.md`: se reparte por
  archivos en trozos de hasta 120 KB (`review/packet-NN.md`, como mucho 8;
  BCSX-R25). El orquestador hace una pasada de cada revisor por trozo y
  entrega un solo informe fundido (LGTM solo si todas lo son). Si hacen falta
  más trozos, o un solo archivo supera el límite, se listan los archivos y se
  pide revisarlos en el worktree.
- Cada paquete tiene un **ID** (huella de `packet.md`, las mediciones IRIS
  completas y las maestras si las hay, el documento aprobado y `wiki/risk_zones.md`).
  `review submit --packet <ID>` exige el ID del
  paquete que recibió el revisor: un informe de un paquete anterior se
  rechaza, y los ya entregados quedan obsoletos si el paquete cambia.
- `review submit` aplica el contrato binario: `[✅ LGTM]` exacto o solo
  hallazgos `- [Pn] archivo:línea — resumen — escenario`. Además:
  - los hallazgos solo pueden citar archivos cambiados;
  - el informe no puede contener secretos (G4);
  - cada hallazgo puede declarar su confianza (`[P1|8]`, de 1 a 10);
  - el informe puede terminar con el bloque «## Para la persona» (BCSX-R24:
    prioridad, esfuerzo, modos de fallo y cumplimiento del documento), que el
    gate muestra a la persona del HITL; es informativo y nunca invalida el
    informe: las entradas mal escritas, por encima de un límite o con
    archivos de prioridad que no son cambiados se descartan y solo se cuentan;
  - solo se acepta contra el paquete vigente.
- **Procedencia (BCSX-R29):** `review/<rol>.json` puede llevar `provider` y
  `free`. Los fija quien entrega el informe con `SubmitFrom` (el Orquestador),
  nunca el texto del modelo. `Submit` y `review submit` no los registran, y un
  informe sin ellos es de un revisor normal. Un informe con `free: true` se
  valida y bloquea como los demás, pero `6_Filtro_de_Riesgo` exige entonces
  aprobación humana. En una revisión por trozos basta con que un gratuito haga
  una pasada para que el informe fundido sea gratuito. Permisos, material que se
  envía y avisos: [Revisor gratuito de
  respaldo](../Orchestrator/README.md#revisor-gratuito-de-respaldo-free_reviewers).
- Si el worktree cambia (un commit, una edición sin commitear o el contenido
  de un archivo sin seguimiento), el paquete y los informes anteriores dejan de
  valer, y `review status` no da el panel por completo hasta repetir la
  revisión.

## Compilación y uso

```bash
cd 4_Revisores/engine
export CGO_ENABLED=0
go vet ./... && go test -count=1 ./...
go build -o ../review ./cmd/review      # Windows: go build -o ..\review.exe .\cmd\review

cd ../..
4_Revisores/review packet GengiSWAP/gengis_task/<slug> --vault 0_Brain/vault
4_Revisores/review submit GengiSWAP/gengis_task/<slug> --packet <ID> --reviewer quality --file informe_quality.md
4_Revisores/review status GengiSWAP/gengis_task/<slug>
```
