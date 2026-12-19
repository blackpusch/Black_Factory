---
name: intake-triage
description: Recibir una petición, normalizarla en un WorkItem y asignarle carril (FTD, ASDD, CONSULTA o ACLARAR) con el motor determinista `intake`, consultando 0_Brain.
---

# Skill `intake-triage` (Equipo `1_Intake`)

## Cuándo usarla

Cada vez que llega una petición nueva (incidencia, mejora o pregunta) y antes de
que intervenga `2_Spec_Writer`.

## Comandos (`intake`; `intake.exe` en Windows)

```text
1_Intake/intake new --title "<título>" (--request "<texto>" | --from-file <archivo>) [--dir 1_Intake/work_items]
1_Intake/intake validate <WorkItem.md> [--json]
1_Intake/intake triage <WorkItem.md> [--vault 0_Brain/vault] [--json]
```

Códigos de salida de `triage`: `0` FTD o ASDD, `1` WorkItem inválido o error,
`2` uso incorrecto, `3` CONSULTA, `4` ACLARAR. Sin `--dir`, `new` guarda el
WorkItem en `<raíz del repo>/1_Intake/work_items/`. Con `--vault`, la bóveda
debe existir: si no, `triage` falla en lugar de omitir las zonas de riesgo.

## Procedimiento

1. **Crear el WorkItem** con `intake new`. Copia la petición literal; no la
   reformules.
2. **Consultar 0_Brain** con la skill `brain-query` (`brain query` y
   `brain context` sobre las rutas probables). Anota en «Notas de triaje» lo
   consultado y tus supuestos.
3. **Rellenar los campos del agente** en el frontmatter, con los criterios
   siguientes:
   - `authorizes_change`:
     - `yes` si la petición autoriza hacer el cambio;
     - `no` si solo pide evaluar opciones o recomendar un enfoque;
     - `unclear` si dudas si autoriza implementar. En ese caso escribe en
       `clarification_question` la pregunta para el usuario.
   - `scope_size`: `bounded` si el trabajo es acotado; `large` si el cambio es
     grande. Solo sirve para estimar y dividir el trabajo: **no** abre ASDD.
   - «Decisiones abiertas»: una viñeta por decisión que el usuario aún debe
     tomar. Si de ella depende la implementación o un criterio de aceptación,
     escríbelo: `- <decisión> — condiciona: <qué depende de ella>`. Esa es la
     razón concreta que abre ASDD. Una decisión sin «condiciona» es
     independiente y se queda en FTD.
   - `decisions_interdependent`: `true` si quedan **varias** decisiones
     abiertas que se condicionan entre sí. El motor exige al menos 2, cada una
     con «condiciona». En otro caso, `false`.
   - `affected_paths`: lista inline (`[src/a/, src/b.go]`) con las rutas que
     probablemente se tocarán. El motor las cruza con `wiki/risk_zones.md`.
     Cada ruta debe existir en el repositorio, salvo un archivo nuevo con
     extensión dentro de un directorio existente. Un directorio que aún no
     existe se rechaza: si el pedido crea un paquete nuevo, lista sus archivos
     (`[server/store/progress.go]`), no `server/store/`.
4. **Ejecutar `intake triage`** con `--vault`. El motor asigna el carril y
   escribe `lane`, `lane_reason`, `risk_zones` y `triaged_at`. **No edites esos
   campos a mano.**
5. **Actuar según el carril:**
   - `FTD`: pasa a `2_Spec_Writer` como documento FTD (alcance, tareas y
     evidencia de que se completaron).
   - `ASDD`: pasa a `2_Spec_Writer` para una especificación que el usuario
     aprueba antes del plan y la implementación.
   - `CONSULTA`: responde la consulta. No pasa a construcción.
   - `ACLARAR`: haz al usuario la pregunta de `clarification_question` y vuelve
     al paso 3 con su respuesta.

## Ejemplos de referencia

- «Añade una columna al CSV de pedidos con el total que ya muestra la
  pantalla»: `yes`, `bounded`, `false` → **FTD**.
- «Permite exportar pedidos por organización», cuando aún hay que decidir qué
  pedidos ve cada rol: `yes`, con «- Qué pedidos ve cada rol — condiciona: la
  consulta, el archivo exportado y las pruebas de aceptación» → **ASDD**.
- «Aplica el nuevo estilo de botón en las cuarenta pantallas»: `yes`,
  `large`, sin decisiones abiertas → **FTD** dividido en tareas. El filtro de
  riesgo pedirá revisión humana si el diff lo justifica.

## Reglas

- **G4:** no copies contraseñas, tokens ni cadenas de conexión en el WorkItem.
  `intake validate` lo bloquea.
- **Privacidad:** los WorkItems viven en `1_Intake/work_items/`, ignorado por
  Git.
- Las zonas de riesgo **no cambian el carril**: solo se marcan para
  `6_Filtro_de_Riesgo`.
