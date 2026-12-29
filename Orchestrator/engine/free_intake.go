package orchestrator

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// Carpeta aislada del intake gratuito.
//
// Un proveedor gratuito (opencode, grok) no admite carpetas adicionales, así
// que su único directorio de trabajo es una carpeta temporal nueva que BF
// prepara con:
//
//   - copia/: los archivos versionados en el commit HEAD del repositorio
//     destino, leídos con git (nunca del disco), sin .git, sin enlaces
//     simbólicos, sin submódulos y sin la configuración o las instrucciones
//     que un agente podría cargar como propias;
//   - omitidos.txt: lo que no se copió, con el motivo;
//   - criterios.md: copia de la skill de triaje.
//
// La carpeta se borra siempre al terminar: con éxito, con error y con
// cancelación.

const (
	freeIntakeCopyDir      = "copia"
	freeIntakeOmittedFile  = "omitidos.txt"
	freeIntakeCriteriaFile = "criterios.md"
)

// freeIntakeTempParent es la carpeta donde se crean las carpetas temporales;
// vacía significa la carpeta temporal del sistema. Las pruebas la cambian
// para comprobar que no queda nada.
var freeIntakeTempParent = ""

// freeIntakeAgentFiles son los nombres de archivo (en minúsculas) que se omiten
// en cualquier carpeta.
var freeIntakeAgentFiles = map[string]bool{
	"agents.md":      true,
	"claude.md":      true,
	"gemini.md":      true,
	"grok.md":        true,
	"opencode.json":  true,
	"opencode.jsonc": true,
}

// freeIntakeAgentDirs son los nombres de carpeta (en minúsculas) cuyo
// contenido se omite entero, estén donde estén.
var freeIntakeAgentDirs = map[string]bool{
	".opencode": true,
	".claude":   true,
	".grok":     true,
	".gemini":   true,
	".codex":    true,
	".agents":   true,
}

// errFreeIntakeCollision indica que el destino ya existe (dos rutas de HEAD
// que el sistema de archivos no distingue).
var errFreeIntakeCollision = errors.New("ya existe")

// freeIntakeOmission es una ruta de HEAD que no se copió.
type freeIntakeOmission struct {
	Path   string
	Reason string
}

// withFreeIntakeDir prepara la carpeta aislada del gratuito a partir del HEAD
// de repo y de la skill criteria, llama a fn con su ruta y la borra siempre
// al volver, también si la preparación o fn fallan o si ctx se cancela. Si la
// preparación falla, fn no se llama y se devuelve el error.
func withFreeIntakeDir(ctx context.Context, repo, criteria string, fn func(dir string) error) (err error) {
	dir, err := os.MkdirTemp(freeIntakeTempParent, "bf-intake-gratuito-*")
	if err != nil {
		return fmt.Errorf("no se pudo crear la carpeta del gratuito: %w", err)
	}
	defer func() {
		if rmErr := os.RemoveAll(dir); rmErr != nil {
			err = errors.Join(err, fmt.Errorf("no se pudo borrar la carpeta del gratuito: %w", rmErr))
		}
	}()
	if err := prepareFreeIntakeDir(ctx, repo, criteria, dir); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn(dir)
}

// prepareFreeIntakeDir llena dir (que ya existe y está vacía) con copia/,
// omitidos.txt y criterios.md.
func prepareFreeIntakeDir(ctx context.Context, repo, criteria, dir string) error {
	skill, err := os.ReadFile(criteria)
	if err != nil {
		return fmt.Errorf("no se pudieron leer los criterios del intake: %w", err)
	}
	head, err := irisGitHead(ctx, repo)
	if err != nil {
		return fmt.Errorf("no se pudo leer HEAD del repositorio: %w", err)
	}
	entries, err := freeIntakeListTree(ctx, repo, head)
	if err != nil {
		return err
	}
	var blobs []freeIntakeTreeEntry
	var omitted []freeIntakeOmission
	for _, e := range entries {
		if reason := freeIntakeSkipReason(e); reason != "" {
			omitted = append(omitted, freeIntakeOmission{Path: e.Path, Reason: reason})
			continue
		}
		blobs = append(blobs, e)
	}
	copyDir := filepath.Join(dir, freeIntakeCopyDir)
	if err := os.Mkdir(copyDir, 0o755); err != nil {
		return fmt.Errorf("no se pudo crear la carpeta %s: %w", freeIntakeCopyDir, err)
	}
	if err := freeIntakeWriteBlobs(ctx, repo, copyDir, blobs, &omitted); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, freeIntakeOmittedFile), freeIntakeOmittedText(omitted), 0o644); err != nil {
		return fmt.Errorf("no se pudo escribir %s: %w", freeIntakeOmittedFile, err)
	}
	if err := os.WriteFile(filepath.Join(dir, freeIntakeCriteriaFile), skill, 0o644); err != nil {
		return fmt.Errorf("no se pudo escribir %s: %w", freeIntakeCriteriaFile, err)
	}
	return nil
}

// freeIntakeTreeEntry es una entrada de `git ls-tree -r`.
type freeIntakeTreeEntry struct {
	Mode string
	Type string
	Hash string
	Path string
}

// freeIntakeListTree lista recursivamente el árbol del commit head.
func freeIntakeListTree(ctx context.Context, repo, head string) ([]freeIntakeTreeEntry, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "ls-tree", "-r", "-z", "--full-tree", head)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-tree: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	var entries []freeIntakeTreeEntry
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		meta, p, ok := bytes.Cut(rec, []byte{'\t'})
		if !ok {
			return nil, fmt.Errorf("git ls-tree devolvió una línea inesperada: %q", rec)
		}
		f := strings.Fields(string(meta))
		if len(f) != 3 {
			return nil, fmt.Errorf("git ls-tree devolvió una línea inesperada: %q", rec)
		}
		entries = append(entries, freeIntakeTreeEntry{Mode: f[0], Type: f[1], Hash: f[2], Path: string(p)})
	}
	return entries, nil
}

// freeIntakeSkipReason devuelve por qué una entrada no se copia, o "" si se
// copia.
func freeIntakeSkipReason(e freeIntakeTreeEntry) string {
	if _, err := freeIntakeSafeRel(e.Path); err != nil {
		return "ruta rechazada: " + err.Error()
	}
	switch {
	case e.Mode == "120000":
		return "enlace simbólico"
	case e.Mode == "160000" || e.Type == "commit":
		return "submódulo"
	case e.Type != "blob" || (e.Mode != "100644" && e.Mode != "100755"):
		return "no es un archivo normal"
	}
	parts := strings.Split(e.Path, "/")
	for _, d := range parts[:len(parts)-1] {
		if freeIntakeAgentDirs[strings.ToLower(d)] {
			return "configuración de agente"
		}
	}
	if freeIntakeAgentFiles[strings.ToLower(parts[len(parts)-1])] {
		return "configuración de agente"
	}
	return ""
}

// freeIntakeSafeRel valida una ruta relativa de HEAD (con «/») y la devuelve
// en el formato del sistema. Rechaza toda ruta que saldría de la carpeta o
// que tocaría .git: absolutas, con «..», «.», componentes vacíos, barras
// invertidas, «:» o caracteres de control.
func freeIntakeSafeRel(p string) (string, error) {
	if p == "" {
		return "", errors.New("vacía")
	}
	if strings.ContainsAny(p, "\\:") {
		return "", errors.New("contiene «\\» o «:»")
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("contiene caracteres de control")
		}
	}
	if strings.HasPrefix(p, "/") || path.IsAbs(p) {
		return "", errors.New("es absoluta")
	}
	for _, c := range strings.Split(p, "/") {
		switch {
		case c == "" || c == "." || c == "..":
			return "", errors.New("sale de la carpeta")
		case strings.EqualFold(c, ".git"):
			return "", errors.New("está dentro de .git")
		}
	}
	rel := filepath.FromSlash(p)
	if !filepath.IsLocal(rel) {
		return "", errors.New("sale de la carpeta")
	}
	return rel, nil
}

// freeIntakeWriteBlobs escribe cada blob de HEAD dentro de copyDir con
// `git cat-file --batch`, como archivo normal sin permiso de ejecución.
func freeIntakeWriteBlobs(ctx context.Context, repo, copyDir string, blobs []freeIntakeTreeEntry, omitted *[]freeIntakeOmission) error {
	if len(blobs) == 0 {
		return nil
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "cat-file", "--batch")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("git cat-file: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("git cat-file: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("git cat-file: %w", err)
	}
	go func() {
		w := bufio.NewWriter(stdin)
		for _, b := range blobs {
			if _, err := w.WriteString(b.Hash + "\n"); err != nil {
				break
			}
		}
		_ = w.Flush()
		_ = stdin.Close()
	}()
	werr := freeIntakeReadBatch(bufio.NewReader(stdout), copyDir, blobs, omitted)
	if werr != nil {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_, _ = io.Copy(io.Discard, stdout)
	}
	waitErr := cmd.Wait()
	if werr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return werr
	}
	if waitErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("git cat-file: %v: %s", waitErr, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// freeIntakeReadBatch lee la salida de `git cat-file --batch` en el orden de
// blobs y escribe cada contenido en su ruta.
func freeIntakeReadBatch(r *bufio.Reader, copyDir string, blobs []freeIntakeTreeEntry, omitted *[]freeIntakeOmission) error {
	for _, b := range blobs {
		header, err := r.ReadString('\n')
		if err != nil {
			return fmt.Errorf("git cat-file: no devolvió %s: %w", b.Path, err)
		}
		f := strings.Fields(header)
		if len(f) != 3 || f[0] != b.Hash || f[1] != "blob" {
			return fmt.Errorf("git cat-file: respuesta inesperada para %s: %q", b.Path, strings.TrimSpace(header))
		}
		size, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil || size < 0 {
			return fmt.Errorf("git cat-file: tamaño inválido para %s: %q", b.Path, f[2])
		}
		content := io.LimitReader(r, size)
		if err := freeIntakeWriteFile(copyDir, b.Path, content, size); err != nil {
			if !errors.Is(err, errFreeIntakeCollision) {
				return err
			}
			// Dos rutas que solo difieren en mayúsculas en un sistema que no
			// las distingue: se conserva la primera y se anota la otra.
			if _, err := io.Copy(io.Discard, content); err != nil {
				return fmt.Errorf("git cat-file: %w", err)
			}
			*omitted = append(*omitted, freeIntakeOmission{Path: b.Path, Reason: "choca con otra ruta en este sistema de archivos"})
		}
		if nl, err := r.ReadByte(); err != nil || nl != '\n' {
			return fmt.Errorf("git cat-file: salida mal terminada tras %s", b.Path)
		}
	}
	return nil
}

// freeIntakeWriteFile crea copyDir/rel (con sus carpetas) como archivo normal
// sin permiso de ejecución y copia size bytes de src. Comprueba que el destino
// quede dentro de copyDir y no sobrescribe nada que ya exista.
func freeIntakeWriteFile(copyDir, rel string, src io.Reader, size int64) error {
	local, err := freeIntakeSafeRel(rel)
	if err != nil {
		return fmt.Errorf("ruta rechazada %q: %w", rel, err)
	}
	dst := filepath.Join(copyDir, local)
	if within, err := filepath.Rel(copyDir, dst); err != nil || !filepath.IsLocal(within) {
		return fmt.Errorf("ruta rechazada %q: sale de la carpeta", rel)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("no se pudo crear la carpeta de %s: %w", rel, err)
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s: %w", rel, errFreeIntakeCollision)
	}
	if err != nil {
		return fmt.Errorf("no se pudo escribir %s: %w", rel, err)
	}
	n, err := io.Copy(f, src)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n != size {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return fmt.Errorf("no se pudo escribir %s: %w", rel, err)
	}
	return nil
}

// freeIntakeOmittedText redacta omitidos.txt: una línea por ruta de HEAD que
// no se copió, con el motivo.
func freeIntakeOmittedText(omitted []freeIntakeOmission) []byte {
	var b strings.Builder
	b.WriteString("Rutas versionadas en HEAD que existen en el repositorio pero no se copiaron en " + freeIntakeCopyDir + "/:\n")
	if len(omitted) == 0 {
		b.WriteString("(ninguna)\n")
	}
	for _, o := range omitted {
		p := o.Path
		if strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			p = strconv.Quote(p)
		}
		fmt.Fprintf(&b, "- %s (%s)\n", p, o.Reason)
	}
	return []byte(b.String())
}
