package orchestrator

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// StaleBinary es un binario de etapa compilado antes que su código fuente.
type StaleBinary struct {
	Binary string    // ruta relativa a la factoría, p. ej. 6_Filtro_de_Riesgo/gate
	Built  time.Time // fecha del binario
	Source string    // archivo fuente más nuevo, relativo a la factoría
	Edited time.Time // fecha de ese archivo
}

// StaleBinaries busca, para cada <etapa>/engine/cmd/<bin>, el binario
// <etapa>/<bin> y lo compara con el .go (sin pruebas), go.mod o go.sum más
// nuevo de su módulo y de los módulos locales que reemplaza en go.mod. Un
// binario ausente no se informa (puede no usarse).
func StaleBinaries(root string) []StaleBinary {
	var out []StaleBinary
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		engine := filepath.Join(root, e.Name(), "engine")
		cmds, err := os.ReadDir(filepath.Join(engine, "cmd"))
		if err != nil {
			continue
		}
		var src string
		var newest time.Time
		for _, dir := range append([]string{engine}, localReplaces(engine)...) {
			if p, t := newestSource(dir); t.After(newest) {
				src, newest = p, t
			}
		}
		for _, c := range cmds {
			if !c.IsDir() {
				continue
			}
			bin := filepath.Join(root, e.Name(), c.Name())
			fi, err := os.Stat(bin)
			if err != nil || fi.IsDir() {
				continue
			}
			if newest.After(fi.ModTime()) {
				relBin, _ := filepath.Rel(root, bin)
				relSrc, _ := filepath.Rel(root, src)
				out = append(out, StaleBinary{Binary: filepath.ToSlash(relBin), Built: fi.ModTime(), Source: filepath.ToSlash(relSrc), Edited: newest})
			}
		}
	}
	return out
}

// localReplaces devuelve los directorios de los «replace X => ../ruta» de go.mod.
func localReplaces(module string) []string {
	f, err := os.Open(filepath.Join(module, "go.mod"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var dirs []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		_, target, ok := strings.Cut(sc.Text(), "=>")
		if !ok {
			continue
		}
		target = strings.TrimSpace(target)
		if strings.HasPrefix(target, "./") || strings.HasPrefix(target, "../") {
			dirs = append(dirs, filepath.Join(module, filepath.FromSlash(strings.Fields(target)[0])))
		}
	}
	return dirs
}

func newestSource(dir string) (string, time.Time) {
	var path string
	var newest time.Time
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != dir && (strings.HasPrefix(name, ".") || name == "testdata" || name == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if !(strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")) && name != "go.mod" && name != "go.sum" {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.ModTime().After(newest) {
			path, newest = p, fi.ModTime()
		}
		return nil
	})
	return path, newest
}
