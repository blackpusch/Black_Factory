# Plantilla: correccion_hallazgos v1

# Mapa de Tarea: <ID_DE_LA_TAREA> — Corrección de Hallazgos de Auditoría (<LISTA_HALLAZGOS>)
Plantilla: correccion_hallazgos v1

**Objetivo genérico:** Remediar hallazgos priorizados de auditoría (`<LISTA_HALLAZGOS>`, p. ej. accesibilidad, cobertura E2E de mutación, guards de entorno o rendimiento) en una rama dedicada y entorno efímero aislado, demostrando mediante hash SHA256 que `<RUTA_BD_REAL>` permanece intacta y generando `<RUTA_REPORTE_FINAL>/<NOMBRE_REPORTE>.md`.

**Reglas globales aplicables:** Acatamiento obligatorio de las reglas globales **G1–G6** de `gengis_swap_common.md` (no copiar su texto aquí).

## Alcance
- Puede modificar: `<REPO_APLICACION>/<RUTAS_CODIGO_O_TEMPLATES>`, `<REPO_APLICACION>/<CARPETA_PRUEBAS_EFIMERAS>/**`, `<RUTA_REPORTE_FINAL>/<NOMBRE_REPORTE>.md` (exclusivamente sobre la rama `<RAMA_TRABAJO>`)
- Mutación de datos (G3): únicamente `<BD_EFIMERA>` en puerto efímero `<PUERTO_EFIMERO>`
- Solo lectura: `<REPO_UMBRELLA_O_AJENOS>/**`, `<RUTA_BD_REAL>`, ramas de otros frentes (`<RAMA_PROTEGIDA>`), `<RAIZ_GENGISWAP>gengis_task/<ID_DE_LA_TAREA>/workspace/verificacion/` (si aplica) y entregables en `[x] hecho`
- Prohibido: Mutar `<RUTA_BD_REAL>`, ejecutar pruebas de mutación fuera de `<PUERTO_EFIMERO>` / `<BD_EFIMERA>`, mezclar cambios o commits de `<RAMA_PROTEGIDA>`, ejecutar `git add .`, `git add -A`, `git reset --hard`, `git push --force` o `git clean`, modificar entregables en `[x] hecho`, `workspace/qa/` o `workspace/verificacion/`
- Si un chunk exige salirse del alcance, el Chef marca [!] y NO lo ejecuta.

## Directorio de Destino Real
- Repositorio de implementación: `<REPO_APLICACION>` (rama `<RAMA_TRABAJO>`)
- Suite y entorno efímero: `<REPO_APLICACION>/<CARPETA_PRUEBAS_EFIMERAS>/` (puerto `<PUERTO_EFIMERO>`, BD `<BD_EFIMERA>`)
- Reporte final consolidado: `<RUTA_REPORTE_FINAL>/<NOMBRE_REPORTE>.md`

## Supuestos y Stack Tecnológico
- **Backend / Servidor local:** `<STACK_BACKEND>` (ej. Python `<VERSION_PYTHON>`, Flask, Waitress en puerto `<PUERTO_EFIMERO>`).
- **Frontend / Plantillas:** `<STACK_FRONTEND>` (ej. Jinja2, Bootstrap, CSS).
- **Testing y Auditoría:** Playwright (`@playwright/test`), `@axe-core/playwright`, Lighthouse CLI, hash SHA256 (`Get-FileHash` en Windows/PowerShell, `shasum -a 256` en macOS, `sha256sum` en Linux), Git.
- **Aislamiento estricto:** Las pruebas mutantes operan únicamente con `<BD_EFIMERA>` y guards de seguridad activos que abortan si la URL o BD no corresponden al entorno efímero.
- **Máx. intentos por chunk:** 3

## Árbol de Carpetas Esperado
```text
<REPO_APLICACION>/
├── <RUTAS_CODIGO_O_TEMPLATES>/          (cambios puntuales por hallazgo en <RAMA_TRABAJO>)
├── <CARPETA_PRUEBAS_EFIMERAS>/
│   ├── package.json
│   ├── playwright.config.js
│   ├── <SCRIPT_SEED_EFIMERO>
│   ├── <SCRIPT_VERIFICACION_AISLAMIENTO>
│   └── tests/
│       ├── <SPEC_MUTACIONES>.spec.js
│       └── <SPEC_A11Y>.spec.js
└── <NOMBRE_REPORTE>.md                  (si reside en la raíz además de <RUTA_REPORTE_FINAL>)
```

## Contratos entre Pasos
- **Chunk 01 (Ubicación / Aislamiento) -> Chunk 02:** Confirma rama `<RAMA_TRABAJO>`, ausencia de mezcla con `<RAMA_PROTEGIDA>` y estado limpio o pendiente controlado.
- **Chunk 02 (Entorno Efímero y Guards) -> Chunk 03 y 04:** Garantiza servidor efímero en `<PUERTO_EFIMERO>` con `<BD_EFIMERA>` y guards que abortan ante URL/BD reales.
- **Chunk 03 (Correcciones) -> Chunk 04:** Entrega ajustes puntuales en templates/código listos para re-verificación.
- **Chunks 04 y 05 -> Chunk 06 (Integración):** Producen salidas de suite `<COMANDO_SUITE_EFIMERA>`, hashes SHA256 de `<RUTA_BD_REAL>`, capturas Antes/Después y mediciones comparables de rendimiento para el reporte final.

## Estructura Típica de Chunks (Guía de Segmentación y Verificación)

> Contrato de verificación (detalle en gengis_swap_common.md, sección Motor): el campo Verificación de cada chunk real lleva uno o varios comandos válidos para el intérprete del sistema donde corre gengis (sh -c en macOS/Linux, cmd.exe /S /C en Windows), unidos solo por «,», «;», «y», «e», «o», «and» u «or». Cuando un chunk de esta guía da variantes POSIX (sh -c) y Windows (cmd.exe), copia al campo Verificación del chunk real solo la secuencia de tu sistema, sin la etiqueta ni la subviñeta: en un archivo de chunk, una subviñeta se sumaría a los comandos. Los comandos se ejecutan con el repo destino como directorio de trabajo (o la carpeta de la tarea si no hay destino), así que todo lo que esté fuera de él, como el workspace de la tarea, va con ruta absoluta. Los valores que un comando necesite (hashes, conteos esperados) se fijan antes de gengis plan. Las líneas «Nota» de esta guía no se copian al chunk.

*(Ciclo de anillo, `Modo QA` y decisiones del `[AUTOR]` según `gengis_swap_common.md`; todo chunk requiere **Prueba de que puede fallar**.)*
1. **`01_ubicacion_y_rama.md`:** Verificar repositorio, rama `<RAMA_TRABAJO>`, commits respecto a `<RAMA_PROTEGIDA>` e integridad inicial de `<RUTA_BD_REAL>`.
   - *Verificación:* `<CMD_REPO_LIMPIO>` y `<CMD_RAMA>`
     - POSIX (sh -c): `s=$(git -C "<REPO_APLICACION>" status --porcelain) && test -z "$s"` y `test "$(git -C "<REPO_APLICACION>" branch --show-current)" = '<RAMA_TRABAJO>'`
     - Windows (cmd.exe): `powershell -NoProfile -Command "$s = git -C '<REPO_APLICACION>' status --porcelain; if ($LASTEXITCODE -ne 0 -or $s) { exit 1 }"` y `powershell -NoProfile -Command "if ((git -C '<REPO_APLICACION>' branch --show-current) -ne '<RAMA_TRABAJO>') { exit 1 }"`
   - *Prueba de que puede fallar:* Estar en una rama distinta de `<RAMA_TRABAJO>` (p. ej. `<RAMA_PROTEGIDA>`), una ruta de repositorio inválida o archivos sin commitear en `<REPO_APLICACION>` hacen salir la verificación con código distinto de `0`. Si `<REPO_APLICACION>` es el repo destino, el motor commitea antes lo que está dentro del alcance: la limpieza solo detecta lo que queda fuera (que además falla por `ScopeViolations`).
   - Nota: el SHA256 inicial de `<RUTA_BD_REAL>` (ruta absoluta) lo calcula el Preparador al redactar los chunks, antes de `gengis plan`, y lo fija como `<SHA256_INICIAL>` en los chunks 04 y 06; no lo produce el Chef al ejecutar este chunk (los chunks ya están congelados).
2. **`02_entorno_efimero_y_guards.md`:** Implementar o verificar `<SCRIPT_SEED_EFIMERO>`, guard de puerto `<PUERTO_EFIMERO>` y `<SCRIPT_VERIFICACION_AISLAMIENTO>` (SHA256 antes/después).
   - *Verificación:* `<COMANDO_PRUEBA_GUARD_Y_AISLAMIENTO>`
   - *Prueba de que puede fallar:* El comando debe abortar al apuntar a puerto/BD real y mantener el hash SHA256 idéntico: apuntar la variable de entorno al puerto o a `<RUTA_BD_REAL>` debe provocar aborto inmediato (o disparar falla si el guard no detiene la ejecución).
3. **`03_correccion_hallazgos_codigo.md`:** Aplicar fixes mínimos por hallazgo (`<LISTA_HALLAZGOS>`, ej. `<main>`/skip-link, contraste/encabezados, rutas/plantillas) dentro de `Puede modificar`.
   - *Verificación:* `<COMANDO_SINTAXIS_O_LINT>`
   - *Prueba de que puede fallar:* Introducir un error de sintaxis en la plantilla/archivo editado hace fallar el lint con código distinto de `0`. Tocar un archivo fuera de `<RUTAS_CODIGO_O_TEMPLATES>` lo detecta el propio motor (`ScopeViolations`) y el QA falla.
4. **`04_verificacion_e2e_a11y.md`:** Ejecutar la suite unificada E2E de mutaciones y Axe en `<VIEWPORT_DESKTOP>` y `<VIEWPORT_MOBILE>`, más verificación de hashes SHA256 de `<RUTA_BD_REAL>`.
   - *Criterio de aceptación:* Salida completa sin truncar, conteo de tests pasados/fallidos y hashes SHA256 idénticos antes/después.
   - *Verificación:* `<CMD_SUITE_EFIMERA>` y `<CMD_HASH_BD>`
     - POSIX (sh -c): `cd "<REPO_APLICACION>/<CARPETA_PRUEBAS_EFIMERAS>" && <COMANDO_SUITE_EFIMERA>` y `echo '<SHA256_INICIAL>  <RUTA_BD_REAL>' | shasum -a 256 -c -`
     - Windows (cmd.exe): `cd /d "<REPO_APLICACION>\<CARPETA_PRUEBAS_EFIMERAS>" && <COMANDO_SUITE_EFIMERA>` y `powershell -NoProfile -Command "if ((Get-FileHash '<RUTA_BD_REAL>' -Algorithm SHA256 -ErrorAction Stop).Hash -ne '<SHA256_INICIAL>') { exit 1 }"`
   - *Prueba de que puede fallar:* Revertir temporalmente un fix de accesibilidad o mutar un byte de `<BD_EFIMERA>`/`<SPEC_MUTACIONES>` falla la aserción E2E/Axe; un hash de `<RUTA_BD_REAL>` distinto de `<SHA256_INICIAL>` hace salir la comprobación de hash con código distinto de `0`.
   - Nota: `<RUTA_BD_REAL>` va absoluta (el hash corre sin el `cd` de la suite); en Linux, `shasum -a 256 -c -` se sustituye por `sha256sum -c -`, con dos espacios entre hash y ruta.
   - Nota: los artefactos que genere la suite (cobertura, snapshots, cachés) deben estar en `.gitignore` o fuera del repo destino: el motor no los commitea en ese intento y aparecen como cambios en el siguiente QA.
5. **`05_evidencia_visual_y_performance.md`:** Generar capturas Antes/Después (Desktop/Mobile) y correr mediciones comparables de Lighthouse (`<N_CORRIDAS>` corridas Antes vs Después sobre `<PUERTO_EFIMERO>`).
   - *Criterio de aceptación:* Artefactos en `workspace/` y reportes JSON/HTML generados.
   - *Verificación:* `<COMANDO_VERIFICAR_REPORTES>`
     - POSIX (sh -c): `test -s "<RUTA_REPORTE_JSON>"`
     - Windows (cmd.exe): `powershell -NoProfile -Command "if (-not (Test-Path '<RUTA_REPORTE_JSON>')) { exit 1 }; if ((Get-Item '<RUTA_REPORTE_JSON>').Length -eq 0) { exit 1 }"`
   - *Prueba de que puede fallar:* Un reporte JSON inexistente o vacío (p. ej. con el servidor de `<PUERTO_EFIMERO>` detenido) hace salir la verificación con código distinto de `0`. Que falte una corrida de Lighthouse respecto a `<N_CORRIDAS>` es una comprobación semántica **G5**.
   - Nota: `<RUTA_REPORTE_JSON>` va absoluta.
6. **`06_reporte_final_integracion.md` (Integración):** Consolida `<RUTA_REPORTE_FINAL>/<NOMBRE_REPORTE>.md` con estado real por hallazgo (`resuelto` / `parcial` / `no resuelto`), métricas, hashes y comandos reproducibles (**Regla R2**: regenerar completo desde cero).
   - *Verificación:* `<CMD_EXISTE_REPORTE>` y `<CMD_HASH_BD>`
     - POSIX (sh -c): `test -f "<RUTA_REPORTE_FINAL>/<NOMBRE_REPORTE>.md"` y `echo '<SHA256_INICIAL>  <RUTA_BD_REAL>' | shasum -a 256 -c -`
     - Windows (cmd.exe): `powershell -NoProfile -Command "if (-not (Test-Path '<RUTA_REPORTE_FINAL>\<NOMBRE_REPORTE>.md')) { exit 1 }"` y `powershell -NoProfile -Command "if ((Get-FileHash '<RUTA_BD_REAL>' -Algorithm SHA256 -ErrorAction Stop).Hash -ne '<SHA256_INICIAL>') { exit 1 }"`
   - *Prueba de que puede fallar:* Si falta `<NOMBRE_REPORTE>.md` o el hash final de `<RUTA_BD_REAL>` difiere de `<SHA256_INICIAL>`, la verificación sale con código distinto de `0`.
   - Nota: `<RUTA_REPORTE_FINAL>` y `<RUTA_BD_REAL>` van absolutas.

## Definición de Terminado (DoD)
- Todos los hallazgos en `<LISTA_HALLAZGOS>` atendidos o diagnosticados con evidencia numérica verificable (cero afirmaciones sin salida de comando o captura).
- Suite `<COMANDO_SUITE_EFIMERA>` y pruebas Axe ejecutadas contra `<PUERTO_EFIMERO>` / `<BD_EFIMERA>` con hash SHA256 de `<RUTA_BD_REAL>` idéntico antes y después.
- Trabajo aislado en `<RAMA_TRABAJO>` sin contaminación de `<RAMA_PROTEGIDA>`.
- `<RUTA_REPORTE_FINAL>/<NOMBRE_REPORTE>.md` generado aplicando **R2**, con estado real por hallazgo y comandos exactos de reproducción.
