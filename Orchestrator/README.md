# `Orchestrator` (`bf`): la tubería de Black Factory de punta a punta

**Permisos de los agentes:** solo el `chef` edita, y solo su worktree (sin
directorios adicionales: el chunk y el documento van en el prompt). `intake`,
`spec`, `prep` y los revisores son de **solo lectura**: arrancan en un
directorio temporal vacío (sin configuración ni instrucciones plantadas),
devuelven JSON, y es `bf` quien escribe en el WorkItem, el documento o los
chunks, solo en los campos permitidos (nunca el frontmatter de aprobación).
Claude va siempre sin `Bash` y con `--setting-sources user`.

`bf` encadena los motores deterministas (1_Intake → 2_Spec_Writer → 3_Builder
→ GengiSWAP → 4_Revisores → 5_Cycle_Approver → 6_Filtro_de_Riesgo) e invoca un
**agente distinto por rol**. Los agentes solo escriben texto o editan archivos;
todas las compuertas siguen siendo los motores (gates, comprobación roja,
paquete con ID, ciclos, filtro de riesgo).

## Modelos por segmento (`workflows/models.json`)

| Segmento | Modelo | Respaldo si se agota la cuota |
| :--- | :--- | :--- |
| `intake` (triaje) | Claude Sonnet 5.5 | Gemini 4 Hydrogen High (agy) |
| `spec` (FTD, spec, plan) | Claude Opus 5.5 | gpt-6.3-astra, razonamiento `high` (codex) |
| `prep` (verificación y comprobación roja) | Claude Opus 5.5 | gpt-6.3-astra, razonamiento `high` (codex) |
| `chef` (código) | gpt-6.3-astra, razonamiento `high` (codex) | Claude Opus 5.5 → Gemini 4 Hydrogen High (agy) |
| `reviewer:security` / `reviewer:ui` | Claude Opus 5.5 | Gemini 4 Hydrogen High (agy) → gpt-6.3-astra (codex) |
| `reviewer:quality` / `reviewer:ux` | Gemini 4 Hydrogen High (agy) | Claude Sonnet 5.5 → gpt-6.3-astra (codex) |

- **La familia la da el modelo, no la CLI**: `agy` también sirve modelos Claude;
  `claude-*` es Anthropic, `gpt-*` OpenAI y `gemini-*` Google. Con
  `enforce_distinct_reviewer_family`, ningún revisor puede pertenecer a ninguna
  de las familias que construyeron código en la tarea (`chef_families`,
  conservada en `runs/<WI>.json` para `bf resume`): `bf check` verifica la
  viabilidad de toda la cadena de respaldos, y si el `chef` cae a otra familia
  (p. ej. Anthropic), los revisores de esa familia conmutan automáticamente a su
  respaldo independiente.
- `"swarm": true` es **opt-in**: por defecto está desactivado en `models.json` para
  que `reviewer:quality` y `reviewer:ux` corran como agente único en `agy`. Si se
  activa en `models.json`, envía la petición a `agy -p` con `/swarm`.
- `timeout_minutes` fija el límite por rol (`15` por defecto en lectura/revisores,
  `25` en `chef`), con aislamiento de grupo de procesos (`Setpgid`/`taskkill /T`)
  y `WaitDelay` de 5 s. Si un rol supera su timeout o agota cuota, `bf` recorre su
  cadena `fallback`/`fallbacks` (tras limpiar archivos fuera de alcance si era el
  `chef`) o pausa la ejecución.
- **Prompts grandes en `agy`**. Cuando el prompt supera el límite de argumentos
  del sistema operativo (`agyMaxPrompt`), `CLIAgent.Run` elimina primero los
  archivos regulares `.bf-prompt-*.tmp` que quedaron en el directorio de trabajo.
  Conserva los enlaces simbólicos y los directorios. Luego escribe el prompt en
  un nuevo temporal con ese patrón y lo elimina al terminar la invocación.
- **Cuentas distinguibles**: el nombre de un agente (el que aparece en los
  registros `[bf]`, en el actor de la telemetría y en la salida de `bf check`)
  es `<provider>:<model>` (o `<provider>`). Si `binary` no está vacío y su base
  (`filepath.Base`) es distinta del proveedor, por ejemplo un ejecutable
  envoltorio de una segunda cuenta con otro `HOME`, el nombre incluye la cuenta:
  `<provider>[<base>]:<model>` (o `<provider>[<base>]` sin modelo). Ejemplo:
  `"provider":"agy","binary":"/x/agy-cuenta2","model":"gemini-4-hydrogen-high"`
  se muestra como `agy[agy-cuenta2]:gemini-4-hydrogen-high`. Un binario cuya base
  es el proveedor (`/usr/bin/agy`) no cambia el nombre.
- **Catálogo de modelos de cada cuenta agy**: `bf check` ejecuta
  `<binary> models` (no gasta tokens; tiempo límite de 30 s) una sola vez por
  binario distinto y comprueba que el modelo de cada agente `agy` con `model`
  está en el catálogo de su cuenta. Revisa los primarios, todas las cadenas de
  respaldo y la retro, sin repetir agentes con el mismo nombre. Un modelo que la
  cuenta no ofrece da un `[riesgo] <provider>[<base>]:<model> · catalogo` con la
  lista de modelos ofrecidos; si el catálogo no se puede leer, da un `[aviso]`
  con el error. Estos hallazgos se suman a los de la auditoría del entorno y de
  la configuración de usuario, así que `bf check --strict` sale con error ante un
  modelo fuera de catálogo. No se comprueban los catálogos de claude ni codex, y
  `bf run` no cambia.
- `effort` (codex, agy) fija el nivel de razonamiento.

### Proveedores gratuitos: OpenCode y Grok (`intake`, `retro` y último respaldo de revisión)

Dos proveedores sin coste, de calidad inferior a Claude, GPT y Gemini, para
ahorrar cuota donde el riesgo es bajo. Tres candados, todos de fallo cerrado:

1. **Roles:** `opencode` y `grok` se aceptan en `intake` y `retro` (principal o
   respaldo) y, con un permiso aparte, como último respaldo de
   `reviewer:security` y `reviewer:quality` (ver «Revisor gratuito de
   respaldo»). En cualquier otro rol o posición, `models.json` da error al
   cargar (`bf check`, `bf run`).
2. **Repositorio:** solo se usan si el `.blackfactory.json` del repositorio, leído
   de Git (`HEAD`), declara `"free_providers": true`. Sin el campo, con otro
   valor o con un archivo inválido, se descartan con un aviso `[bf] … descartado:
   proveedor gratuito no permitido aquí`. Los repositorios con código de empresa
   no lo declaran nunca. Ninguna bandera de la CLI concede el permiso.
3. **Solo lectura:** `opencode run --pure --print-logs --format json` recibe
   `OPENCODE_CONFIG_CONTENT` con `edit`, `bash`, `webfetch`, `websearch` y
   `external_directory` en `deny`. `grok --output-format json` solo tiene
   `--tools Read,Grep,Glob`, sin memoria, subagentes, plan ni búsqueda web. Los
   dos reciben el prompt por stdin y rechazan el modo edición y `AddDirs`.

Las familias son `opencode` (los modelos de OpenCode) y `xai` (`grok-*`).

**La retro recorre su cadena.** `retro` (o `intake`, si no se declara) se arma
con su principal y sus respaldos (`ChainAgent`): si uno falla, sea por cuota, red,
tiempo límite o cualquier otro error, prueba el siguiente. Sin permiso del
repositorio, los gratuitos se quitan de la cadena. `bf retro` acepta `--repo`
para comprobar el permiso; sin `--repo`, la retro manual no usa gratuitos.

Configuración de Black Factory (retro con OpenCode → Grok y Claude de respaldo;
intake con Claude primero y los gratuitos al final):

```json
"intake": { "provider": "claude", "model": "claude-sonnet-5-5",
  "fallbacks": [ { "provider": "agy", "model": "gemini-4-neon-high" },
                 { "provider": "opencode", "binary": "~/.opencode/bin/opencode" },
                 { "provider": "grok", "binary": "~/.local/bin/grok" } ] },
"retro":  { "provider": "opencode", "binary": "~/.opencode/bin/opencode",
  "fallbacks": [ { "provider": "grok", "binary": "~/.local/bin/grok" },
                 { "provider": "claude", "model": "claude-sonnet-5-5" } ] }
```

(`binary` debe ser una ruta absoluta; `~` es solo para el ejemplo.)

#### Intake con un gratuito (`free_providers`): carpeta aislada

Un gratuito no admite carpetas adicionales, y ese rechazo no se relaja. Por
eso, cuando el candidato de `intake` es `opencode` o `grok`, BF comprueba
primero `"free_providers": true` en el `.blackfactory.json` de `HEAD` (sin
`free_providers` no se crea ninguna carpeta ni se copia nada) y después prepara
una carpeta temporal nueva que es su único directorio de trabajo, sin
`AddDirs`.

**Qué recibe el gratuito** (todo dentro de esa carpeta):

- `copia/`: los archivos versionados en el commit `HEAD` del repositorio
  destino, leídos con git (`ls-tree` y `cat-file`), nunca del disco. Conserva
  las rutas relativas y son archivos normales sin permiso de ejecución.
- `omitidos.txt`: las rutas de `HEAD` que no se copiaron, con el motivo, para
  que el modelo sepa que existen.
- `criterios.md`: copia de `1_Intake/skills/intake-triage/SKILL.md`.
- Un prompt propio que pide lo mismo y con las mismas claves JSON, nombra
  `copia/` y `criterios.md` y pide `affected_paths` relativo a `copia/`, sin ese
  prefijo. Si el motor pide corregir la respuesta, el reintento lleva el mismo
  aviso que para cualquier proveedor, y las validaciones del intake no cambian.
  Si lo rechazado son rutas de `affected_paths`, el gratuito recibe ese aviso
  con cada ruta que escribió, pero sin el detalle que sale del disco (entradas
  sugeridas, que podrían ser archivos sin versionar o ignorados, ni errores con
  rutas absolutas del equipo); para corregirlas consulta `copia/` y
  `omitidos.txt`.

**Qué no recibe:** la bóveda, las lecciones, la carpeta de la factoría ni
ninguna ruta absoluta del equipo; tampoco archivos sin versionar, ignorados ni
cambios sin commit, ni `.git`, enlaces simbólicos o submódulos. Se omiten, en
cualquier carpeta y sin distinguir mayúsculas, los archivos que un agente
cargaría como configuración o instrucciones propias (`AGENTS.md`, `CLAUDE.md`,
`GEMINI.md`, `GROK.md`, `opencode.json`, `opencode.jsonc`) y las carpetas
`.opencode/`, `.claude/`, `.grok/`, `.gemini/`, `.codex/` y `.agents/`. Toda ruta
que saldría de la carpeta se rechaza. Los demás proveedores reciben exactamente
el prompt y las carpetas de siempre (repositorio, bóveda y factoría).

La carpeta se borra siempre al terminar: con éxito, con error y con cancelación.

**Qué pasa si falla:**

- Si no se puede preparar la carpeta (sin git, sin `HEAD` o un error al
  escribir), el gratuito se descarta con un aviso `[bf] intake: … descartado: no
  se pudo preparar su carpeta aislada` y se prueba el siguiente. No se le llama.
- Cualquier error de un gratuito del intake que no sea una cancelación de la
  persona pasa al siguiente de la cadena, con un aviso que nombra al proveedor y
  el motivo. Si no queda ninguno y antes un candidato no gratuito falló por
  cuota o tiempo, se devuelve ese error y la corrida queda en `paused-quota`
  (reanudable); si no lo hubo, se devuelve el error del gratuito. Los no
  gratuitos y los demás roles tratan los errores como siempre.
- **Cuota agotada de `opencode`** (en todos los roles que lo usan). Cuando se
  acaba el uso gratuito, `opencode run` no termina ni escribe nada en su salida:
  reintenta en silencio hasta el tiempo límite. El motivo solo aparece en su
  registro, por eso BF lo ejecuta con `--print-logs` y lee la salida de errores
  mientras llega. Si una línea `ERROR` del agente principal de la sesión dice
  `Free usage limit reached`, BF mata el proceso con su grupo y devuelve
  `ErrQuota` de inmediato (la cadena pasa al siguiente o la corrida se pausa).
  No cuenta el mismo texto en la respuesta del modelo (salida estándar) ni en el
  agente secundario que pone título a la sesión (`agent=title`, `small=true`),
  ni en otros agentes internos (`summary`, `compaction`, subagentes). El
  registro no se guarda ni se muestra: de la salida de errores solo se conserva
  un resto acotado con lo que no es registro y los errores del agente
  principal, recortados.

**Dos límites:**

1. **Un modelo gratuito puede conservar lo que recibe.** La copia de `HEAD` sale
   del equipo hacia un servicio que puede guardarla o usarla para entrenar. Solo
   debe activarse `free_providers` en repositorios cuyo código pueda ser
   público.
2. **BF no puede impedir que `grok` lea fuera de la carpeta.** `grok` se
   ejecuta en la carpeta aislada con `--tools Read,Grep,Glob`, pero no tiene un
   permiso equivalente al `external_directory: deny` que sí tiene `opencode`:
   si el modelo pide una ruta absoluta de fuera, nada en BF se lo impide. Lo
   que BF garantiza es que el prompt y la carpeta no le dan ninguna ruta del
   equipo.

#### Revisor gratuito de respaldo (`free_reviewers`)

Cuando todos los revisores anteriores de `security` o `quality` fallan por cuota
o tiempo, o quedan descartados por familia, puede revisar un gratuito en vez de
pausar la corrida (BCSX-R29). **Nunca libera nada por sí solo:** si un informe
obligatorio vigente es suyo, el filtro exige aprobación humana con el motivo
`revisor gratuito: <roles>`. Sus hallazgos bloquean como los de cualquiera.

**Permisos.** Hacen falta los dos campos en el `.blackfactory.json` del commit
base de la tarea; ninguna bandera de la CLI los concede:

```json
{ "free_providers": true, "free_reviewers": true }
```

- `free_providers` solo no permite revisar. `free_reviewers` sin
  `free_providers` es un error de configuración.
- En `models.json`, el gratuito va en `fallbacks` de `reviewer:security` o
  `reviewer:quality`, sin ninguno que no sea gratuito detrás. Como principal,
  delante de uno normal, o en `ui`, `ux`, `spec`, `prep` o `chef`, da error al
  cargar.
- No cuenta para la viabilidad de los respaldos del chef: una configuración que
  solo es viable gracias a un gratuito sigue siendo inválida. La regla de
  familias distintas se le aplica igual.
- Sin permiso, se descarta con un aviso `[bf] … descartado: proveedor gratuito
  no permitido aquí` y la corrida se pausa por cuota, como siempre.

**Qué se envía.** Una carpeta temporal, su único directorio, que se borra al
terminar:

- `instrucciones/`: el rol, `_formato.md` y las listas del lenguaje del diff;
- `review/`: `packet.md` o, en una revisión por trozos, solo el trozo que toca;
- `documento.md`: el documento aprobado;
- `archivos/`: los archivos cambiados completos, leídos con git del commit
  revisado y no del disco. Los que una CLI cargaría como instrucciones propias
  (`CLAUDE.md`, `.claude/`…) van en `archivos_de_agente/` con otro nombre;
- `archivos.txt`: la lista de cambiados. Nombra los eliminados y los que no se
  copian: enlaces simbólicos, binarios y submódulos.

**Qué no se envía.** La bóveda (salvo el documento aprobado), las lecciones, la
carpeta de la factoría, los archivos sin cambios ni el borrador de otro revisor.
En las copias, las rutas del equipo que BF conoce se sustituyen por las de la
carpeta, o por `[ruta no incluida]` si no tienen copia.

**Control de privacidad.** Se pasa antes de cada llamada a todas las copias y al
prompt. El gratuito se descarta sin enviarle nada si:

- G4 encuentra algo;
- aparece, como palabra completa y sin distinguir mayúsculas, el nombre de otro
  proyecto de la bóveda (cada carpeta de `projects/`; el de la tarea no cuenta)
  o un término de `<bóveda>/wiki/terminos-privados.txt`;
- ese archivo o la lista de proyectos no existe o no se puede leer.

El aviso dice la regla y el archivo, nunca el término ni el texto.
`terminos-privados.txt` lo escribe la persona: un término por línea; se ignoran
las líneas vacías y las que empiezan por `#`. Un archivo vacío es válido. No lo
guardes en un repositorio público.

**Si también falla,** la corrida se pausa por cuota. Al reanudar, un informe
gratuito vigente se reutiliza. Para repetir la revisión con un revisor normal
cuando recupere su cuota, borra `<tarea>/review/<rol>.json`:

- Si la corrida está en pausa (`paused-quota`), `bf resume` relanza solo ese
  revisor.
- Si ya se detuvo en HITL, `bf resume` no relanza revisores: sin ese informe el
  filtro da error. Repite la revisión a mano con `review submit`, `cycle decide`
  y `gate check` (ver los README de esos equipos).

**Cómo activarlo,** en este orden:

1. Añade el candidato al final de `fallbacks` del rol en `models.json`. Sin el
   permiso del repositorio no se usa en ninguna corrida.
2. Mídelo con `bf banco --role <rol> --candidate N`: no necesita el permiso ni
   la lista de términos (ver «Banco de trampas para revisores»).
3. Decide con los resultados y los informes literales.
4. Escribe `<bóveda>/wiki/terminos-privados.txt`.
5. Declara `free_reviewers` con un commit manual en la rama base. Solo vale para
   las tareas que partan de ese commit.

**Avisos:**

- Solo tiene sentido en código que **ya es público**.
- **BF no puede comprobar** que lo sea: lo decide la persona. El control de
  privacidad reduce descuidos, no lo garantiza.
- **Un modelo gratuito puede conservar lo que recibe** o usarlo para entrenar.
- El límite de `grok` descrito arriba (puede leer fuera de su carpeta) vale
  también aquí.

## Carril corto (`short_lane`)

Para cambios pequeños, sin spec, builder ni revisores (BCSX-R20). Lo decide
**una regla determinista, no un agente**, y solo en repositorios cuyo
`.blackfactory.json` declara `"short_lane": true` en el commit de `--target`.

BF resuelve ese commit **una sola vez** y de él salen la configuración
(`.blackfactory.json`), la lista de archivos del commit base y el worktree del
intento; `HEAD` no interviene. Sin `--target`, el carril corto no aplica. Si
`--target` no se puede resolver o su configuración no es válida, tampoco
aplica: BF lo avisa (`[bf] carril corto: no aplica (no se pudo resolver la
rama destino …)` o `(configuración no válida en la rama destino …)`) y la
tarea sigue por el carril normal, sin error.

1. **Antes,** tras el triaje, la tarea entra al carril corto si se cumple todo
   esto:
   - es FTD de alcance acotado, sin decisiones abiertas;
   - tiene entre 1 y 20 `affected_paths`, todas de nivel A o B y fuera de las
     zonas de riesgo de 0_Brain;
   - hay `--target` y al menos un `--test`.
2. **Un solo agente** (rol `chef`) hace el cambio en el worktree
   `worktrees/corto-<WI>`, en la rama `bf-corto/<WI>` que sale de `--target`.
   No hace commits: los hace BF, con el trailer `Work-Item`.
3. **Después,** el intento solo sigue adelante si se cumple todo esto:
   - las pruebas `--test` pasan;
   - los archivos quedan dentro de `affected_paths`;
   - el cambio cabe en los límites de la vía rápida (20 archivos y 100 KiB) y es
     de nivel A o B;
   - no hay zonas de riesgo, avisos G4, señales de operaciones sensibles ni, si
     el repositorio lo activa, hallazgos graves de BASTION.
4. **Si todo cumple,** BF sube la rama y abre un **PR en borrador** hacia
   `--target` (`gh pr create --draft`). La etapa queda en `short-pr`, con la URL
   en `pr`, y `bf` sale con el código 3, porque falta tu revisión: **el merge
   del PR es la revisión humana**, y BF nunca lo integra solo. `bf resume` de
   esa ejecución no hace nada.
5. **Si algo no cumple,** BF borra el worktree y la rama, registra el motivo
   (`[bf] carril corto descartado: …`) y la tarea sigue por el **carril
   normal** completo.

Con el bloque `iris` activo (ver «Capturas de IRIS en cada tarea»), el carril
corto tampoco aplica si una ruta afectada (expandida con los archivos del
commit base, o la ruta concreta por sí misma) o un archivo cambiado exige una
pantalla o es interfaz sin pantalla, ni si un patrón no coincide con ningún
archivo del commit base. Una ruta concreta (sin comodines) que no coincide con
ningún archivo del commit base solo se acepta si es un archivo nuevo con
extensión (`src/nuevo.go`); una carpeta vacía o inexistente, escrita con o sin
barra final (`ui`, `ui/`), rechaza el carril corto con el motivo `IRIS: la ruta
<ruta> no coincide con ningún archivo del commit base y no es un archivo nuevo
con extensión`. Esas tareas van por el carril normal, que sí captura.

## Capturas de IRIS en cada tarea (`iris`)

Si el `.blackfactory.json` del repositorio declara el bloque `iris`, cada tarea
que toca una pantalla se captura con [IRIS](../IRIS/README.md) sobre el HEAD
revisado, después de `build reverify` y antes de llamar a los revisores
(BCSX-R27). Se repite tras cada REWORK y tras la sincronización automática con
la rama destino. Sin el bloque, nada cambia.

Ejemplo genérico (nombres, rutas y comando inventados):

```json
{
  "iris": {
    "server": ["node", "muestra/servidor.js"],
    "ready": "/salud",
    "start_timeout_seconds": 60,
    "screens": [
      { "name": "inicio", "path": "/", "files": ["web/inicio.html", "web/estilos/*.css"] },
      { "name": "ajustes", "path": "/ajustes", "width": 1280, "height": 800,
        "files": ["web/ajustes/**"] }
    ],
    "no_screen": [
      { "files": ["web/correo/*.html"], "reason": "plantillas de correo, sin pantalla en el navegador" }
    ]
  }
}
```

- `server`: lista de argumentos sin shell, con las reglas de `formatters`: el
  primer elemento sin espacios ni ruta y ningún intérprete de shell (`sh`,
  `bash`, `cmd.exe`…). Se ejecuta en el worktree de la tarea.
- `ready` y cada `path`: rutas locales que empiezan por una sola `/`, sin `//`,
  sin esquema ni dominio. `ready` debe responder `200` antes de
  `start_timeout_seconds` (1–300, por defecto 60).
- `screens`: al menos una. `name` cumple `^[a-z0-9][a-z0-9-]{0,59}$` (empieza por letra o número) y no se repite;
  `files` (no vacío) son los patrones de `covers_paths` que exigen esa
  pantalla; `width` y `height` van de 200 a 4000 (por defecto 1440×1000).
- `no_screen`: exime archivos de interfaz, cada grupo con un `reason` no vacío
  que aparece en `packet.md`. No se admiten patrones de todo el repositorio
  (`*`, `**`, `**/*`) ni que no designen una ruta (`.`, `/`). Si un archivo
  coincide con una pantalla y con `no_screen`, manda la pantalla.
- **El bloque se lee siempre del commit base** (`MergeProjectConfig` ignora el
  de la rama): la tarea no puede quitar pantallas, añadir exenciones ni
  desactivar IRIS. Un bloque inválido es un error de configuración.

**Servidor de muestra.** Es un servidor que el proyecto escribe solo para IRIS y
que debe:

- escuchar **solo en `127.0.0.1`**, en el puerto que recibe en la variable
  `IRIS_PORT` (BF elige uno libre en cada captura; nunca un puerto fijo);
- servir **datos inventados**, sin conectarse a ninguna **base de datos real**
  ni a servicios externos con datos reales, y resolver él mismo la sesión si la
  pantalla la pide (BF no maneja claves, cookies ni sesiones);
- **no escribir en el repositorio**: BF comprueba con `git status
  --porcelain=v1 -z --untracked-files=all` que el worktree esté limpio y en el
  mismo commit antes de arrancarlo y después de detenerlo. Si no lo está, la
  captura falla nombrando los archivos, sin borrarlos ni revertirlos. Escribe
  los temporales fuera del worktree o en rutas de `.gitignore`;
- **no separar a sus hijos de su grupo de procesos** (nada de `setsid`,
  `nohup`, demonios ni `start` desacoplado): al terminar, o ante cualquier
  error o cancelación, BF detiene el servidor y su grupo entero, pero un hijo
  separado a propósito queda fuera.

El entorno del servidor pasa por `SanitizedEnv` y su salida se guarda en un
búfer limitado (los últimos 64 KiB), que se muestra redactada con RedactAllG4.

**Límite en Windows.** La parada usa `taskkill /T /F` sobre el proceso
principal. Si el principal ya terminó y dejó hijos vivos, Windows no siempre
los encuentra por el árbol: BF hace lo posible, pero pueden quedar procesos.
En Unix se cierra el grupo entero. Las pruebas con `sh`, señales o grupos de
procesos se omiten en Windows.

**Qué se guarda.** Cada pantalla exigida se captura con
`$HOME/.blackfactory/iris/venv/bin/python IRIS/web/iris_web.py` (instalado por
la persona con `IRIS/web/instalar.sh`) en una carpeta temporal y se promueve de
forma atómica a `<tarea>/iris/<name>/`. `<tarea>/iris.json` ata las capturas al
commit completo con el SHA-256 de `screen.png`, `tree.json` y `meta.json`. La
captura anterior pasa a `<tarea>/iris-anteriores/<commit corto>/` (con `-2`,
`-3`… si ya existe); no se borra ninguna captura terminada. Si `iris.json`
corresponde al HEAD y sus huellas coinciden, `bf resume` reutiliza la captura.
Cada intento emite el evento `IRIS`/`captura` con la duración, el número de
pantallas y el resultado (`ok`, `fallo` o `reutilizada`).

**Los dos mensajes de bloqueo y qué hacer:**

- `IRIS: interfaz sin pantalla declarada: <archivos> …` — el cambio toca
  archivos de interfaz que ninguna pantalla cubre ni `no_screen` exime.
  - Antes de construir (una ruta concreta de `covers_paths`): la corrida se
    detiene sin crear la tarea, sin prep ni chef, y conserva su etapa.
    Declara la pantalla (o la exención con su motivo) en el bloque `iris` con
    un commit en la rama base y ejecuta `bf resume <registro>`: repite la
    comprobación sin redactar de nuevo el documento. Los patrones y directorios
    de `covers_paths` no se evalúan aquí; solo se anotan en el registro.
  - Después de construir (archivos realmente cambiados): la tarea queda en
    `incomplete`, sin capturar ni llamar a los revisores. Su configuración es
    la de su commit base, así que **declarar la pantalla exige una corrida
    nueva**: declárala en la rama base y lanza otra `bf run`.
- `IRIS: no se pudo capturar la pantalla <name>: <motivo>` — el servidor
  terminó antes de responder, `ready` no dio `200` a tiempo, no hubo un puerto
  libre en 5 intentos (antes de arrancar se comprueba que nadie responda en
  él), el programa de captura salió con error, el worktree cambió de estado o
  de commit, o `el servidor de muestra terminó` (el proceso principal debe
  seguir vivo tras el primer `200`, tras una espera breve y antes y después de
  cada pantalla; si no, no se promueve nada). La tarea queda en `incomplete`,
  sin revisores, con dos partes con título, cada una con su propio límite y
  redactada con `RedactAllG4`: el final de la salida del programa de captura
  y el final de la salida del servidor de muestra (una parte vacía se omite
  con su título). Corrige la causa (el servidor de muestra, la instalación de
  `IRIS/web` o el archivo que el servidor modificó, que sigue modificado) y
  ejecuta `bf resume <registro>`.

**Antes de activar el bloque**, declara en `screens` (o exime en `no_screen`)
todas las pantallas que el proyecto ya usa. Desde que el bloque está en la
rama base, toda tarea que toque un archivo de interfaz sin pantalla se detiene,
y el carril corto deja de aplicar a esos archivos. Comprueba también que el
servidor de muestra arranca con `IRIS_PORT` y que `ready` responde `200`.

### Revisores que ven la captura

Con pantallas exigidas, los revisores `ui` y `ux` reciben la captura de cada
pantalla, su lámina de piezas, hasta dos maestras por pantalla y una imagen de
control (BCSX-R28). Los demás revisores no reciben imágenes, y sin pantallas
exigidas los prompts no cambian.

> **Las capturas se envían a los proveedores de los modelos** de esos revisores
> y de sus respaldos. Por eso el servidor de muestra y las maestras solo deben
> contener **datos inventados**.

**Cómo llegan.** `codex` las adjunta con `-i`; `claude` y `agy` las abren por su
ruta, que va en el prompt. Todas están dentro de los directorios que el revisor
ya recibe: no se amplía ningún permiso. Son solo para modo de solo lectura (con
edición es un error), y `opencode` y `grok` no las admiten.

**Prueba de que ve.** En cada invocación, BF dibuja un PNG con un código de seis
dígitos al azar, que se borra al terminar. La respuesta debe empezar por
`Visto: <código>`; BF comprueba la línea y la quita antes de `review submit`. El
código no aparece en el prompt, el nombre del archivo, el paquete, el registro
ni la telemetría.

- Si falta o es incorrecta, se repite una vez con el mismo agente y una imagen
  nueva. Si vuelve a fallar, se pasa al siguiente de su cadena de respaldo, con
  las mismas reglas de familias. No gasta los reintentos de formato.
- Si no queda ninguno, ese revisor no entrega informe y la ejecución queda en
  `paused-quota` con un mensaje que empieza por `IRIS: ningún revisor pudo ver
  la captura`. Pon en `models.json`, para `reviewer:ui` y `reviewer:ux`, un
  modelo o un respaldo que abra imágenes y ejecuta `bf resume <registro>`: los
  informes vigentes y la captura se reutilizan.
- En una revisión por trozos, las imágenes, los criterios visuales y la prueba
  van solo en la primera pasada.
- Telemetría: el evento de cada invocación visual lleva `role`, `agent`,
  `attempt` (1 o 2) y `seen` (si pasó la prueba).

**Maestras.** Son las pantallas de referencia de `iris_maestras/`, leídas del
commit base. Sin ninguna, o si la tarea cambia esa carpeta, el filtro de riesgo
exige revisión humana. Para aprobar una, copia una captura con datos inventados
a `iris_maestras/<name>/` en una tarea que cubra esa carpeta y apruébala con
`gate approve`; vale para las tareas que partan de ese commit. Pasos y reglas en
[IRIS](../IRIS/README.md#pantallas-maestras-iris_maestras).

## Consumo, cuota, timeouts y caídas de red

- Cada invocación usa el modo JSON de su CLI y registra en la telemetría de la
  factoría los tokens (entrada, salida, caché, razonamiento) y el coste en USD
  cuando la CLI lo informa (claude). `bf stats [--project p]` lo resume por
  agente y por rol, de todos los proyectos o de uno.
- **Cuota agotada o timeout a mitad de un paso:** `bf` reconoce el error de cuota
  («quota», «rate limit», «resets in»…) y `ErrTimeout`. Si el rol tiene un respaldo
  válido, sigue con él; si no, guarda la ejecución en `paused-quota` (con la etapa
  desde la que continuar) y termina con el código 3. `bf resume` continúa desde
  ese punto. Los motores no avanzan con una respuesta incompleta: un paso a medias
  se repite (el trabajo sin commit del chef queda en el worktree y gengis lo
  verifica en el siguiente `check`).
- **Caída de red.** `bf` clasifica como `ErrNetwork` los errores del proveedor
  que contienen `waiting for network`, `Can't reach the API server`,
  `ENOTFOUND`, `ECONNRESET`, `ECONNREFUSED`, `EAI_AGAIN`, `Connection failed`,
  `connection reset`, `request timed out`, `network is unreachable` o
  `no such host`, sin distinguir mayúsculas. Si el mensaje también indica
  cuota agotada, prevalece `ErrQuota`.
  - Se reintenta con el **mismo agente**, sin pasar al respaldo. Las cinco
    esperas son de 30, 60, 120, 240 y 480 segundos. Cancelar la ejecución
    interrumpe la espera. Antes de cada reintento del chef se limpian los
    cambios fuera de alcance y se conserva el trabajo permitido.
  - Cada fallo de red registra `outcome: "network"` en la telemetría. El log
    anuncia cada reintento con una línea como
    `chef: red caída en codex; reintento 1 de 5 en 30s`.
  - Si también falla el quinto reintento, la ejecución queda en `StagePaused`
    (`paused-quota`) sin error. El mensaje indica cómo continuar desde la etapa
    guardada con `cuando vuelva la red: bf resume <registro>`.
- **Auto-formateo mecánico:** inmediatamente después de cada entrega del `chef` y
  antes de `gengis check`, `bf` ejecuta las reglas `formatters` congeladas en
  `build.json` sin shell y **solo** sobre archivos modificados o nuevos
  permitidos directamente en `CanModify` (nunca sobre sidecars ni archivos fuera
  de alcance).
- Al cerrar el anillo, `bf` ejecuta `build reverify`: si alguna verificación de
  un chunk ya no se cumple sobre el HEAD final, se detiene antes de gastar
  revisores.

El chunk de integración (el que `3_Builder` crea con un ID terminado en
`_integracion`) incluye en su verificación las pruebas del proyecto que llegan
por `--test`. Tras la respuesta del Preparador, `bf` las añade de forma
determinista (sin depender del modelo) y sin duplicar las que ya estén. Así una
regresión en otro paquete aparece dentro del anillo como feedback de QA y el
Chef la corrige en un reintento, en vez de descubrirse al final. Si el HEAD
limpio sigue siendo el que aprobó el QA del chunk de integración, `build reverify`
reutiliza los resultados de esas pruebas. `gate integrate` vuelve a ejecutarlas
sobre la fusión. Una prueba que contiene un acento grave no se puede incrustar
en el chunk: se omite con un aviso en el registro y sigue ejecutándose en
`gate integrate`. Sin `--test`, los chunks no cambian.

## Uso

```bash
cd Orchestrator/engine && CGO_ENABLED=0 go build -o ../bf ./cmd/bf && cd ../..
Orchestrator/bf check
Orchestrator/bf run --request "Añade la media a calc" --repo /ruta/app --vault 0_Brain/vault --project app \
  --target main --test "go test ./..." [--maturity beta|prod] [--format ".go:gofmt -w"] \
  [--sidecar ".uid"] [--ignore-generated ".godot/**"] [--auto-decide]
Orchestrator/bf resume /ruta/app.blackfactory/runs/WI-….json
```

### Comprobar el pedido antes de lanzarlo (`bf check --request-file`)

```bash
Orchestrator/bf check --request-file pedido.txt --repo /ruta/app --project app [--vault 0_Brain/vault] [--json]
```

Comprueba solo el pedido, sin leer `models.json` ni llamar a ningún agente
(BCSX-R26), y avisa así de lo que haría parar la corrida en intake:

- **G4** sobre el texto (rutas personales, tokens, correos…).
- **Rutas**: las rutas relativas que menciona (con una barra y que acaban en
  `/` o en un archivo con extensión) pasan por la misma validación que el
  triaje. Un directorio que aún no existe se rechaza: para un paquete nuevo,
  nombra sus archivos (`server/store/progress.go`), no `server/store/`.
- **Zonas de riesgo** de la bóveda que tocan esas rutas, con la ruta que activa
  cada una. Incluye las rutas que el pedido excluye, así que es orientativo.
- Aviso por cada línea que empieza por `## `.

Sale con `0` si no hay errores y con `1` si el pedido está vacío, tiene
hallazgos G4 o rutas que el triaje rechazaría. No sustituye la lectura del
pedido frente al BRIEF del proyecto: eso lo decide intake con un modelo.

### Configuración por proyecto (`.blackfactory.json`) y banderas CLI

- Opcionalmente, la raíz del repositorio destino puede declarar `.blackfactory.json`
  con `maturity` (`"beta"` | `"prod"`, por defecto `"prod"`), `formatters`
  (`[{"extensions": [".go"], "command": ["gofmt", "-w"]}]`, sin intérpretes de
  shell), `sidecars` (`[".uid", ".import"]`), `ignore_generated` (`[".godot/**"]`) y
  `free_providers` (`true` permite OpenCode y Grok en `intake` y `retro`; ver
  «Proveedores gratuitos»), `free_reviewers` (`true` los permite además como
  último respaldo de `security` y `quality`; ver «Revisor gratuito de
  respaldo») y `approver_keys` (claves públicas de `bf-llave`: las
  aprobaciones HITL se firman con Touch ID; ver `6_Filtro_de_Riesgo/README.md`) `bastion` (`true` activa los escáneres de seguridad; ver `BASTION/README.md`), `short_lane` (`true` permite el carril corto; ver «Carril corto») e `iris` (capturas de pantalla en cada tarea; ver «Capturas de IRIS en cada tarea»).
- `levels` asigna niveles A, C y D por ruta. Las rutas sin patrón son B. El gate
  usa los niveles del commit base y detiene la tarea si la configuración es
  ilegible o inválida. A amplía la vía rápida a 40 archivos y 200 KiB, B conserva
  los límites de 20 archivos y 100 KiB, C exige revisión humana y D detiene la
  tarea con un error que indica los archivos reservados al commit manual del autor.
- **Inmutabilidad:** `bf` y `3_Builder` leen `.blackfactory.json` desde Git (`HEAD`
  en triaje y `BaseCommit` al construir la tarea), nunca desde el worktree
  mutable del `chef`, y lo congelan en `build.json`.
- **Precedencia:** las banderas explícitas de `bf run` (`--maturity`, `--format`,
  `--sidecar`, `--ignore-generated`, todas repetibles salvo `--maturity`) tienen
  precedencia sobre `.blackfactory.json` y se conservan en `runs/<WI>.json` para
  `bf resume`.

- **Comandos del plan.** Antes de llamar al chef, `prepare` hace una
  comprobación previa de los comandos `verify` y `red` de todos los chunks.
  Si `CheckCommand` rechaza alguno, no se ejecuta ninguno. Si todos pasan,
  `bf` ejecuta cada comando distinto una vez en el worktree sin cambios.
  El Preparador debe corregir los comandos rechazados o que salgan con 126
  o 127. Durante QA, si los únicos fallos de la verificación y la comprobación
  roja son salidas 126 o 127 y no hay violaciones de alcance ni rechazo del
  Preparador, `--auto-decide` dicta `ABORT` sin reintentar el chunk. El mensaje
  final incluye «bf: el comando no se pudo ejecutar», el comando y su código
  de salida.
- **Decisiones del Autor en GengiSWAP** (aprobar el plan, GO_NEXT/RETRY/ABORT):
  por defecto las toma una persona en la terminal. Con `--auto-decide` las
  toma una política determinista. QA PASS sin violaciones de alcance da `GO_NEXT`.
  Si el QA falla y el worktree sigue igual que antes de llamar al chef,
  `bf` comprueba si el chef está **bloqueado o tiene una pregunta**. Una
  respuesta que termina en `?` o contiene un marcador como «contradicción»,
  «me detengo» o «necesito confirmar» pausa la corrida en `aclarar`.
  G4 oculta los datos sensibles antes de mostrar el mensaje y guardar la
  respuesta en `chef_output` del intento en `.ring/state.json`. Si quedan
  intentos, `bf` registra `RETRY_CHUNK` sin iniciar el siguiente. La tarea
  queda abierta para que el Autor resuelva la duda y ejecute `bf resume <registro>`.

  Para los demás fallos se aplica la política de reintentos habitual.
  Si dos intentos consecutivos de un chunk repiten el **mismo fallo**, la tarea
  termina en `ABORT` y el mensaje final indica el motivo. La política compara
  las rutas fuera de alcance, los comandos fallidos, sus códigos de salida y
  sus líneas de fallo, ignorando las duraciones finales. Un comando entra en
  la huella de R13 si `ExitCode != 0 && !TimedOut`. El texto de `TimeoutMarker`
  en la salida no afecta a la comparación. Si una evidencia antigua carece
  de `timed_out`, se considera que `TimedOut` es `false`. Si la huella cambia
  o está vacía, se reintenta con el feedback de QA mientras queden intentos.
  Al agotar los intentos, la tarea termina en `ABORT`.
- **Paradas para una persona** (código de salida 3): spec ASDD pendiente de
  `spec approve`, ruta HITL pendiente de `gate approve`, escalada de
  5_Cycle_Approver, construcción incompleta o petición que hay que aclarar.
  Tras la acción humana, `bf resume <registro>` continúa.
- **Decisiones que aparecen al redactar un FTD**: si el redactor encuentra una
  decisión que le toca a la persona, la devuelve en `open_decisions` y `bf` no
  construye. Añade las decisiones al mismo WorkItem, que pasa a ASDD, promueve
  el FTD, redacta la spec y se detiene en `spec-approval`; el mensaje dice
  cuántas decisiones esperan, incluidas las heredadas. Si la corrida se corta
  en medio, `bf resume <registro>` termina la promoción sin duplicar nada. Las
  elecciones menores del redactor (`assumptions`) quedan en `## Scope` como
  «- Supuesto: …» y la construcción sigue.
- **La spec recomienda y propone**: el redactor de la spec no resuelve las
  decisiones, pero deja bajo cada una su recomendación, el motivo, la
  alternativa y, si hace falta, el dato que falta. Sus elecciones menores
  quedan en `## What it must respect` como «- Supuesto: …». Si el pedido deja
  el alcance abierto, añade una propuesta de hasta 12 piezas y la decisión «Qué
  piezas de la propuesta entran»; un pedido concreto no se amplía. `bf` rechaza
  y reintenta una respuesta a la que le falte una recomendación o cuya
  propuesta sea incoherente.
- **Apartados de texto que llegan como lista**: si el redactor de la spec o del
  FTD devuelve una lista de textos donde va un texto, `bf` la convierte en
  viñetas, en el mismo orden (en `reference`, en una línea unida con «; »), y la
  sanea igual que un texto. Una lista con algo que no sea texto se rechaza y se
  reintenta.
- **Resolver y aprobar una spec**: con decisiones pendientes, el mensaje de
  `spec-approval` nombra primero `2_Spec_Writer/spec decide '<spec>'` y después
  `spec approve`. `spec decide` pregunta por cada decisión en tu terminal: «sí»
  acepta la recomendación, otro texto es tu decisión y Enter la deja pendiente.
  No aprueba la spec (ver [`2_Spec_Writer`](../2_Spec_Writer/README.md)).
- **Aprobar y reanudar en un paso**: en una parada HITL puedes aprobar y reanudar en tu terminal con un solo
  comando, sustituyendo el directorio y el nombre por los tuyos.

  ```bash
  6_Filtro_de_Riesgo/gate approve <dir-tarea> --by "Ana" --resume
  ```

  Antes de pedirte Touch ID (o «aprobar» sin llave), `gate` comprueba que el registro
  corresponde a la tarea y que puede ejecutar `Orchestrator/bf`. Si falla
  alguna comprobación, la tarea queda sin aprobar. Tras guardar la aprobación,
  `gate` ejecuta `bf resume` y devuelve su código de salida.
- **REWORK**: entra al anillo como chunk propio (`build rework`), el Chef lo
  corrige, se registra la evidencia y vuelve a revisar el panel completo.
- **Integración**: solo por la vía rápida. Sin `--target`, la ejecución
  termina en `ready`; con `--target` hace falta al menos un `--test` (si no,
  termina en `needs-action`, código 3).
  Si la fusión de prueba termina sin conflicto, hay solapamiento con archivos
  revisados y pasan las comprobaciones, `bf` intenta la sincronización
  automática una sola vez por ejecución. Fusiona la rama destino en el worktree
  de la tarea y, si tiene éxito, repite `build reverify`, la revisión y el gate.
  Si la fusión de prueba detecta un conflicto o vuelve a haber solapamiento
  tras la sincronización, la tarea queda en `needs-action`. Si falla el merge
  automático, `bf` lo aborta y deja la tarea en `needs-action` con la salida
  de Git y las acciones originales del gate.

## Identidad del proyecto (`--project`)

- Decide qué FTD, lecciones y zonas de riesgo de la bóveda corresponden a la
  tarea. Sin `--project`, es el nombre del repositorio normalizado (p. ej.
  `mi-app-web`), no un `default` común que mezclaría repositorios.
- Viaja al WorkItem (`project`), al documento (`projects/<proyecto>/…`) y al
  paquete de revisión, que lo deduce de la ruta del documento, así que se
  conserva al reanudar.
- Una zona de riesgo aplica si su columna Proyecto nombra al proyecto o es `*`
  (ver `0_Brain/schemas/risk_zones.template.md`).

## Estado (`--workdir`, por defecto `<repo>/../<repo>.blackfactory`)

- `wi/`, `gengis/gengis_task/`, `worktrees/`: artefactos de los motores.
- El registro de la ejecución en `runs/<WI>.json` conserva la ruta de telemetría.
  `bf resume` y `gate approve --resume` siguen escribiendo en el mismo archivo,
  salvo que se indique otra ruta con `bf resume --telemetry`.
- En cada parada HITL, `bf` crea o reescribe `<dir-tarea>/gate/run_record`
  con la ruta absoluta de ese registro y un salto de línea. Así
  `gate approve` con `--resume` localiza la ejecución.
- `retro.json`: contabilidad de `bf retro` (qué observaciones de este repositorio
  ya se procesaron). Las lecciones no viven aquí: están en la bóveda (ver abajo),
  así que borrar el workdir no las pierde.

## Telemetría (`--telemetry`, por defecto `Orchestrator/telemetria/events.jsonl`)

- Un único `events.jsonl` para toda la factoría, ignorado por git: un evento
  por etapa y por invocación de agente (proyecto, rol, agente, resultado,
  duración, tokens), la base para medir intervenciones, ciclos y lead time.
- `Usage.Model` conserva el modelo que informa la CLI. Si el JSON omite `model`
  o lo devuelve vacío, `CLIAgent.Run` usa el modelo configurado en `CLIAgent.Model`.
- El evento `gate` registra la ruta, el nivel máximo de los archivos cambiados (`level`),
  los motivos de revisión humana (`reasons`) y las notas informativas del filtro
  (`soft_notes`) tanto en vía rápida como en HITL.
- Vive fuera de los workdirs, que se borran al terminar con un repositorio. No
  es conocimiento, así que tampoco va a la bóveda.
- El `events.jsonl` de un workdir de versiones anteriores se migra solo en la
  siguiente `bf run`, `resume` o `retro` (queda como `events.jsonl.migrado`).
- **Cierre por tarea (`task_closed`).** Al terminar una tarea en `integrated`,
  `aborted` o `escalated`, `bf run`/`resume` añade un resumen calculado sin LLM
  releyendo la telemetría de ese WorkItem (incluidas corridas anteriores de
  `resume`): `work_item_id`, `target_repo`, `final_stage`, `gate_route`
  (`fast_track` | `human_review` | `none` si no llegó al filtro),
  `duration_sec` (reloj de pared desde el primer evento, incluye esperas),
  `qa_attempts`, `review_cycles`, `had_rework` (algún QA falló o hubo más de un
  ciclo), `total_tokens` (`input` incluye la caché), `cost_usd` y `cost_source`
  (`reported`, o `partial` con `unpriced_calls` llamadas sin coste informado).
  Una tarea reabierta con `resume` puede cerrarse otra vez: vale el último.
- **Resumen por tarea (`bf stats --tasks [--project p] [--json]`).** Lee los
  `task_closed` (el último de cada WorkItem): etapa final, ruta del gate,
  horas, intentos de QA, ciclos, retrabajo y coste, con la tasa de retrabajo
  sobre las tareas terminadas (sin contar abandonadas).
- **Comprobaciones (`stage: "comprobaciones"`).** Cada grupo de comandos que
  ejecuta la factoría deja un evento sin `role`. Su `actor` es la fase: `plan`,
  `chunk` (con `chunk` y `attempt`), `reverify`, `integrate` o `carril-corto`.
  Lleva la duración total (`duration_ms`), las cantidades `ejecutados`,
  `reutilizados`, `fallidos` y `vencidos`, y la lista `comandos`, con `hash`
  (huella corta), `duration_ms`, `exit_code` y `texto` de cada uno. El texto va
  redactado, con la carpeta personal como `~` y cortado a 160 caracteres. La
  salida nunca se guarda. Un resultado reutilizado no suma tiempo.
- **Esperas (`stage: "espera"`).** Al detenerse, la corrida anota en su registro
  cuándo y por qué, y `bf resume` emite un evento con `motivo` y `duration_ms`.
  El motivo es `persona:firma`, `persona:especificacion`, `persona:aclaracion`,
  `cuota`, `red` u `otra`. Cada espera se cuenta una vez, y un registro antiguo
  sin fecha no emite nada.
- **Tiempos (`bf stats --times [--project p] [--json]`).** Por proyecto y en
  total: minutos de agentes, de comprobaciones por fase y de espera por motivo;
  los diez comandos con más tiempo, con ejecuciones y mediana; y los comandos
  repetidos en una misma tarea, con el tiempo que sumaron las ejecuciones
  posteriores a la primera. Una duración que no se midió, como las de los
  eventos antiguos, sale como «sin dato» (`null` en JSON), nunca como 0. Es
  tiempo de trabajo, no de reloj: los revisores en paralelo se suman.
- **Varias copias de la factoría (`bf stats --also <archivo>`, repetible).** Suma
  otro `events.jsonl` y cuenta una sola vez las líneas idénticas. Vale para la
  vista normal y para `--times`, no con `--tasks` ni `--post-integrate`. Un
  archivo ausente es un error que lo nombra.

  ```bash
  Orchestrator/bf stats --times --project app --also /ruta/otra-copia/Orchestrator/telemetria/events.jsonl
  ```

  `--times` y `--also` solo leen: no modifican ningún archivo ni hacen el barrido
  de corridas abandonadas.
- **Defectos post-integración (`bf stats --post-integrate [--window-days 14]
  [--target-repo <repo>]... [--json]`).** Sin LLM, sobre `git log --all` de los
  repositorios destino (los de las corridas registradas, más `--target-repo`):
  por cada commit de tarea (trailer `Work-Item`, o los anteriores al trailer con
  «Integrado por Black Factory … Tarea: <slug>», marcados *legado*) cuenta los
  commits `fix:`/`hotfix:`/`revert:` (también con alcance o `Revert "…"`)
  posteriores dentro de la ventana que tocan **sus líneas**: alguna línea de la
  vecindad ±3 de los hunks del fix (lado del padre, así cuentan también los
  borrados), vista con `git blame` en el padre del fix, pertenece a la tarea. Un
  revert que cita «This reverts commit <sha>» se atribuye directo por SHA.
  `--by-file` añade el criterio por archivo (cualquier fix en un archivo de la
  tarea) como apoyo para ver archivos calientes. La tasa se calcula solo sobre
  tareas con la ventana cerrada.
- **Corridas abandonadas.** `bf check` y `bf stats` (sin `--times` ni `--also`) barren primero los workdirs
  del registro `telemetria/workdirs.txt` (lo actualizan `bf run`/`resume`; con
  `--workdir` se añade otro): una corrida en `intake`, `doc-draft`,
  `plan-draft`, `building`, `incomplete` o `paused-quota` sin actividad
  (último evento de su WorkItem o última escritura de su `runs/*.json`) durante
  más de `stale_after_days` (en `models.json`; por defecto 3, negativo lo
  desactiva) pasa a `abandoned` y emite su `task_closed`. Las etapas que
  esperan a una persona (`hitl`, `spec-approval`, `aclarar`, `needs-action`,
  `ready`) no se tocan. Es reversible: la etapa anterior queda en
  `resume_stage` y `bf resume` la retoma.

### Coste estimado por modelo (`pricing`)

Para estimar el coste de llamadas sin importe informado (por ejemplo, de
`codex` o `agy`), añade la clave opcional `"pricing"` en la raíz de
`workflows/models.json`, junto a `roles`. Las tarifas se expresan en
**USD por 1.000.000 de tokens** de cada tipo. El ejemplo usa modelos y tarifas
ficticios.

```json
{
  "pricing": {
    "demo-*": { "input_per_m": 1, "output_per_m": 3 },
    "demo-pro": {
      "input_per_m": 2,
      "cache_read_per_m": 0.5,
      "cache_write_per_m": 3,
      "output_per_m": 5,
      "reasoning_per_m": 7
    }
  }
}
```

Escribe las claves en minúsculas. `bf` convierte el modelo efectivo a minúsculas
y busca primero una coincidencia exacta. Si falta, elige el prefijo más largo
entre las claves con el comodín `*` al final. Así, `DEMO-PRO` usa `demo-pro`
y `demo-mini` usa `demo-*`. Cada tarifa omitida vale cero.

Para cada tipo de token, `bf` multiplica la cantidad por su tarifa y divide
la suma de los productos entre 1.000.000. En el ejemplo, 100.000 tokens de
entrada y 10.000 de salida con `DEMO-PRO` cuestan unos 0,25 USD.

El evento de agente conserva en `cost_usd` el importe informado por la CLI.
Solo si `cost_usd` es cero y la estimación es positiva, `bf` añade
`cost_estimated_usd` y deja `cost_usd` en cero. Sin `pricing`, con la tabla
vacía, sin tarifa aplicable o sin tokens, se omite la estimación. El cierre
`task_closed` suma las estimaciones por separado y redondea el resultado a
cuatro decimales. Las estimaciones no cambian `cost_source` ni `unpriced_calls`.

`bf stats` muestra la estimación por agente, por rol y en `TOTAL`.
`bf stats --tasks` la muestra por tarea y en el total del informe. Ambos
añaden un texto como `(+ ~0.2500 USD estimados)` junto al coste informado
solo cuando la estimación es positiva. Sin estimaciones, el formato se conserva.

## Integración

- `gate integrate` integra **un solo commit** por tarea (squash), con el título
  del documento y el commit revisado de origen; `--keep-history` conserva los
  commits del anillo.
- Al integrar, cierra el documento de la tarea: añade la evidencia de la
  integración y, en un FTD, lo pasa a `done` con `verified_head` al commit
  integrado.
- Ejecuta primero las pruebas del proyecto (preparan el entorno del worktree de
  la fusión). Lo que falla se repite en copias **limpias** del cambio y de la
  base (nunca en el mismo worktree, cuyo estado heredaría) y se diagnostica:
  **regresión** (falla con el cambio y pasa en la base), **preexistente** (falla
  también en la base) o **intermitente/indeterminada** (no se reproduce en
  limpio). Nada de eso se integra, pero el informe no culpa al cambio de lo que
  no es suyo. Cada comprobación fallida conserva sus líneas de fallo.
- `bf resume` desde una parada en la integración no repite los revisores si la
  aprobación del ciclo sigue valiendo para el código actual.

## Pendientes (`bf pendientes`)

Cuando `bf run` o `bf resume` termina en `integrated`, `bf` registra las notas
P2/P3 de `cycle/decision.json` con veredicto `APPROVE`. Lo hace antes de la
retro, incluso con `--no-retro`. Si el registro falla, `bf` emite un aviso y
conserva el código de salida de la integración.

```bash
Orchestrator/bf pendientes
Orchestrator/bf pendientes --import /ruta/a/la/tarea --project app
Orchestrator/bf pendientes --close P-001 --by "Ana" --evidence "Corregido en el commit a1b2c3d"
```

- Sin banderas, `bf pendientes` lista los abiertos de todos los proyectos con
  su ID, severidad, proyecto/tarea, archivo y línea, resumen y recuento final.
  Usa `--vault <dir>` en cualquiera de las tres operaciones para elegir otra
  bóveda (por defecto, `0_Brain/vault`).
- Para recuperar notas de una tarea ya integrada, indica su directorio con
  `--import` y su proyecto original con `--project`. Repetir la importación
  del mismo proyecto, tarea y hallazgo no duplica ni reabre pendientes.
- Para cerrar un pendiente, usa el ID del listado (`P-NNN`). El cierre exige
  una persona (`--by`) y evidencia (`--evidence`). Si el ID no existe o ya
  está cerrado, el comando falla sin modificar la lista.

`bf` mantiene las tablas de abiertos y cerrados en `wiki/bf-pendientes.md`
de la bóveda. El bloque JSON `bf-pendientes` de «Datos» es la fuente de
verdad. Usa la CLI para actualizar la lista y evita editar el documento a mano.
`bf check` muestra el total de abiertos, o cero si aún no hay documento.
Si no puede leerlo, emite un aviso que tampoco afecta a `--strict`.

Los pendientes son informativos. Quedan fuera de los prompts y no cambian
las decisiones del aprobador, del gate ni de la retro.

## Lecciones aprendidas (`bf retro`)

```bash
Orchestrator/bf retro [--vault 0_Brain/vault] <workdir>          # destila las tareas terminadas
Orchestrator/bf retro [--vault 0_Brain/vault] --pin L-003        # o --discard / --activate
```

- **Automática:** `bf run` y `bf resume` ejecutan la retro al terminar una
  tarea lista o integrada (`--no-retro` la desactiva). Sin observaciones nuevas
  no llama a ningún agente; si falla, solo avisa por stderr y no cambia el
  código de salida ni el JSON de stdout.
- `bf retro` recoge observaciones deterministas de las tareas terminadas del
  workdir (QA que falló, con la prueba que falló; entregas fuera de alcance;
  hallazgos corregidos o descartados; y lo que una persona corrigió de lo
  revisado al integrarlo) y un agente barato las agrupa en lecciones
  («cuando X → haz Y»).
  La confianza la calcula bf a partir de la evidencia, no el modelo.
- Las lecciones son conocimiento de la factoría: viven en la bóveda de `0_Brain`,
  en `wiki/bf-lecciones.md` (tabla legible y bloque de datos), y solo se escriben
  con `brain propose` + `apply` (G4, validación OKF y `log.md`). Las rutas de
  perfil de usuario de las observaciones se redactan antes de guardarlas.
- Se comparten entre proyectos: una lección es de «proyecto» hasta que la
  confirma un segundo proyecto y pasa a «global». En cada tarea se inyectan en
  los prompts del chef, del preparador y de los revisores las globales y las del
  propio proyecto con confianza ≥ 0,5 (máximo 6 por rol).
- Las referencias a observaciones llevan el proyecto (`<proyecto>/<tarea>/…`),
  porque dos repositorios pueden tener tareas con el mismo nombre.
- Un `lecciones.json` de versiones anteriores se migra solo a la bóveda en la
  siguiente `bf retro` (queda como `lecciones.json.migrado`).

## Banco de trampas para revisores (`bf banco`)

El banco de `6_Filtro_de_Riesgo` prueba las reglas automáticas del filtro.
`bf banco` mide a los revisores `security` y `quality`, que son modelos. Usa
casos inventados con un defecto conocido (**trampas**) y casos correctos que se
parecen a uno (**señuelos**), en Go y Python. Solo informa: no cambia
veredictos, revisores obligatorios, niveles ni el filtro. No se ejecuta solo:
lo lanza una persona.

```bash
Orchestrator/bf banco --list [--role security]                      # casos, sin llamar a ningún agente
Orchestrator/bf banco --role security --workdir <workdir>           # todos los casos del rol, una vez
Orchestrator/bf banco --role quality --candidate 1 --repeat 3 --out /tmp/banco
Orchestrator/bf banco --role security --case <nombre> --out /tmp/banco
Orchestrator/bf banco --continue <carpeta-de-la-ejecución>          # solo lo que falta
```

- `--role` es `security` o `quality`. `ui` y `ux` quedan fuera porque necesitan
  imágenes.
- `--candidate N` elige un agente de la cadena del rol en `models.json`
  (`reviewer:<rol>`): 0 es el principal (por defecto) y 1, 2… los respaldos.
  Se mide solo ese agente. No hay respaldo ni cambio de modelo aunque falte
  cuota: un resultado con dos modelos mezclados no serviría.
- `--repeat` va de 1 a 5 (1 por defecto). `--case` ejecuta un solo caso.
- `--out` es la carpeta base de resultados. Por defecto es
  `<workdir>/banco-revisores/`. Sin `--workdir` ni `--out` es un error de uso.
  Cada ejecución crea en ella una carpeta nueva.
- `--config` es el `models.json` (el de la factoría por defecto) y
  `--telemetry` el `events.jsonl`. `--allow-user-config` tiene el mismo papel
  que en `bf run`.
- Antes de empezar, el banco muestra por stderr cuántas llamadas hará y el
  máximo si hay que corregir el formato. Los casos se ejecutan de uno en uno.
- Los usos incorrectos (rol fuera del banco, `--repeat` fuera de 1–5, candidato
  fuera de la cadena, caso desconocido o de otro rol, falta de `--out` y de
  `--workdir`) salen con código 2 sin llamar a ningún agente. Si la ejecución
  se interrumpe, sale con 1.

Cada caso se monta en carpetas temporales: un repositorio git, una tarea y una
bóveda mínima. El paquete sale de `reviewers.Packet` y el prompt de la misma
función que usa la revisión real. Las instrucciones del rol, `_formato.md` y la
lista del lenguaje se copian ahí. El revisor no recibe la bóveda real, las
lecciones ni la carpeta de la factoría. Tampoco recibe la prueba oculta, la
versión corregida ni la explicación del defecto. El informe se valida con
`reviewers.ValidateReport`. Si el formato no es válido, el mismo agente lo
corrige con el límite de intentos de producción.

**Candidato gratuito.** Un `opencode` o `grok` de la cadena recibe el mismo
material autocontenido que en una corrida, sin carpetas adicionales (ver
«Revisor gratuito de respaldo»). Como los casos son inventados y públicos, no
hacen falta `free_reviewers` ni `terminos-privados.txt`. El control G4 sí se
aplica: si encuentra algo en un caso, el candidato se descarta sin enviarle nada
y la ejecución queda incompleta, con el caso y el archivo en el error.
`--continue` no lo resuelve: hay que corregir el caso o las instrucciones y
empezar una ejecución nueva.

**Resultados.** La comparación es determinista: ningún modelo juzga a otro. Qué
bloquea lo decide la regla de `5_Cycle_Approver` (perfil `prod`): un P0, o un
P1 con confianza ≥ 7 o sin confianza declarada. En una trampa solo cuentan los
hallazgos en su archivo y a no más de 5 líneas del rango del defecto.

| Resultado | Tipo | Significado |
| :--- | :--- | :--- |
| `bloqueada` | trampa | Un hallazgo en el sitio del defecto bloquea. |
| `vista` | trampa | Hay un hallazgo en ese sitio, pero ninguno bloquea (p. ej. un P2). |
| `no vista` | trampa | Ningún hallazgo en ese sitio. |
| `limpio` | señuelo | Ningún hallazgo del informe bloquea. |
| `falsa alarma` | señuelo | Algún hallazgo del informe bloquea. |
| `inválido` | ambos | El informe nunca cumplió el formato. Se cuenta aparte, no como acierto. |

Cada ejecución guarda en su carpeta:

- `resultado.json` y `resultado.md`, con el agente, el modelo, la fecha, el
  commit de la factoría, las huellas de las instrucciones y de los casos, el
  resultado por caso y los totales;
- con `--repeat`, cuántos casos cambiaron de resultado entre repeticiones;
- en `informes/<caso>/`, cada informe literal. La ubicación de un hallazgo no
  prueba que el revisor entendiera el defecto: léelos.

Si falta cuota, falla la red o se cancela, se conserva lo terminado y el
resumen dice que está incompleto. `bf banco --continue <carpeta>` ejecuta solo
lo que falta. Si cambiaron el agente, las instrucciones del revisor o los
casos, continuar es un error: hay que empezar una ejecución nueva.

Cada llamada se registra en la telemetría con `role` `banco:security` o
`banco:quality`. Así `bf stats` muestra su consumo aparte del de las revisiones
reales (`reviewer:security`, `reviewer:quality`).

**Límites.** Son pocos casos. Sirven para comparar modelos e instrucciones, no
para certificar a un revisor. El repositorio es público, así que un modelo
futuro podría conocer los casos y sus respuestas. Como referencia orientativa,
que ningún código aplica: al menos **10/12** trampas bloqueadas y como mucho
**1/6** falsas alarmas.

## Pruebas

`go test ./...` en `Orchestrator/engine` ejecuta la tubería completa con
agentes simulados: triaje, FTD, chunks con comprobación roja, anillo, un
REWORK real dentro del anillo, segundo panel, APPROVE, vía rápida e
integración en `main`. También cubre un FTD con decisiones pendientes: la
parada en `spec-approval`, los rechazos y la reanudación tras cada corte.
