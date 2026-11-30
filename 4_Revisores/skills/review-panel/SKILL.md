---
name: review-panel
description: Revisar una entrega de 3_Builder con revisores sin contexto previo (seguridad, calidad, UX, UI) según su nivel de riesgo, validar sus informes con el motor `review` y entregar el panel completo a 5_Cycle_Approver.
---

# Skill `review-panel` (Equipo `4_Revisores`)

## Cuándo usarla

Cuando `3_Builder` termina una tarea: el anillo de `gengis` está en `DONE` y
`build evidence` ya llevó la evidencia al documento. También se puede lanzar
antes, como **revisión preliminar**: el paquete lo indica y lista lo que falta,
y `5_Cycle_Approver` no aprobará hasta que la construcción esté completa.

## Comandos (`review`; `review.exe` en Windows)

```text
4_Revisores/review packet <dir-tarea> --vault 0_Brain/vault
4_Revisores/review submit <dir-tarea> --packet <ID> --reviewer <security|quality|ux|ui> --file <informe.md>
4_Revisores/review status <dir-tarea>
```

Códigos de salida: `0` ok (`status`: panel completo), `1` error o panel
incompleto, `2` uso incorrecto.

## Procedimiento

1. **Paquete.** Ejecuta `review packet`. Genera `<dir-tarea>/review/packet.md`
   con el diff del worktree contra su base, los archivos cambiados, la
   evidencia de `gengis` y las zonas de riesgo. También calcula el nivel:
   - **0** (solo documentación o sin cambios): ningún revisor;
   - **1** (código ordinario): `quality`;
   - **2** (zona de riesgo de 0_Brain, rutas sensibles, dependencias,
     instrucciones del arnés de agentes, posibles secretos u operaciones
     sensibles en las líneas añadidas, como emitir una cookie de sesión):
     `security` y `quality`. El paquete lista cada señal con su
     `archivo:línea`.

   `--vault` es obligatorio: sin las zonas de riesgo, el nivel no es fiable.

   Si el diff toca la interfaz, se añaden `ux` y `ui`.
2. **Lanza un revisor por rol obligatorio**, cada uno como **subagente nuevo
   sin el historial de la conversación**. Pásale solo:
   - el prompt de `4_Revisores/reviewers/<rol>.md` y el formato
     `4_Revisores/reviewers/_formato.md`;
   - la ruta del paquete `review/packet.md` y, si existe, la de la bóveda.

   No le des tu opinión ni el razonamiento del constructor: un revisor que lo
   conoce no es independiente.
3. **Guarda la respuesta literal** de cada revisor en un archivo y ejecuta
   `review submit` con `--packet <ID>`: el ID que mostró `review packet` al
   entregar el paquete a ese revisor (también está en la cabecera de
   `packet.md`). Si el paquete se regeneró mientras revisaba, el informe se
   rechaza y hay que repetir la revisión con el paquete actual. Si el motor rechaza el formato, devuelve el error al
   **mismo** revisor para que lo corrija. No lo corrijas tú: alterarías su
   dictamen.
4. **Ejecuta `review status`** hasta que diga «panel completo: true».
5. **Entrega a `5_Cycle_Approver`** la carpeta `<dir-tarea>/review/`, con los
   informes y sus `.json`.

## Reglas

- Si el worktree cambia (por ejemplo, por un arreglo), el paquete y los
  informes dejan de valer: `review status` lo detecta. Repite desde el paso 1.
- No escribas ni edites informes en nombre de un revisor.
- Los informes no pueden contener secretos (G4), y sus hallazgos solo pueden
  citar archivos cambiados del paquete.
