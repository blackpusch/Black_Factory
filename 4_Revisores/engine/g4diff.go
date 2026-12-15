package reviewers

import (
	"fmt"
	"strconv"
	"strings"

	bfcore "blackfactory/pkg/bfcore"
)

// G4Hit es un aviso G4 situado en un archivo y una línea del diff. InTest
// indica que el archivo es una prueba (IsTestPath): solo anota, no cambia el
// nivel de riesgo.
type G4Hit struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Message string `json:"message"`
	InTest  bool   `json:"in_test"`
}

// String devuelve el aviso con el formato de PacketInfo.G4Warnings:
// "<archivo>:<linea>: <mensaje>", más " [prueba]" si InTest.
func (h G4Hit) String() string {
	s := fmt.Sprintf("%s:%d: %s", h.File, h.Line, h.Message)
	if h.InTest {
		s += " [prueba]"
	}
	return s
}

// BCSX-R08: G4 en el diff y su contexto

// ScanG4Diff aplica bfcore.ScanG4All a cada línea de contenido de un diff
// unificado y sitúa cada aviso en su archivo y línea. Recorre el diff igual
// que ScanSignals: las líneas añadidas y las de contexto con la ruta y la
// línea nuevas, y las eliminadas con la ruta y la línea de la versión
// anterior. Las líneas de contexto SÍ se escanean (un secreto que llega por
// una fusión de la rama destino solo aparece como contexto). Las cabeceras del
// diff (diff --git, ---, +++, index, @@…) no se escanean. A diferencia de
// ScanSignals, la documentación también se escanea: G4 aplica a todo.
func ScanG4Diff(diff string) []G4Hit {
	var out []G4Hit
	newFile, oldFile := "", ""
	newLine, oldLine := 0, 0
	header := false
	path := func(raw, prefix string) string {
		p := strings.TrimSuffix(raw, "\t")
		if p == "/dev/null" {
			return ""
		}
		if uq, err := strconv.Unquote(p); err == nil {
			p = uq
		}
		return strings.TrimPrefix(p, prefix)
	}
	scan := func(text, file string, line int) {
		for _, f := range bfcore.ScanG4All(text) {
			out = append(out, G4Hit{File: file, Line: line, Message: f.Message, InTest: IsTestPath(file)})
		}
	}
	for _, l := range strings.Split(diff, "\n") {
		l = strings.TrimSuffix(l, "\r")
		switch {
		case strings.HasPrefix(l, "diff --git ") || strings.HasPrefix(l, "diff --cc ") || strings.HasPrefix(l, "diff --combined "):
			newFile, oldFile, header = "", "", true
		case header && strings.HasPrefix(l, "--- "):
			oldFile = path(strings.TrimPrefix(l, "--- "), "a/")
		case header && strings.HasPrefix(l, "+++ "):
			newFile = path(strings.TrimPrefix(l, "+++ "), "b/")
		case header && !strings.HasPrefix(l, "@@"):
			// resto de la cabecera (index, modos, Binary files…)
		case strings.HasPrefix(l, "@@"):
			header = false
			if m := reHunk.FindStringSubmatch(l); m != nil {
				oldLine, _ = strconv.Atoi(m[1])
				newLine, _ = strconv.Atoi(m[2])
			}
		case strings.HasPrefix(l, "+"):
			scan(l[1:], orFile(newFile, oldFile), newLine)
			newLine++
		case strings.HasPrefix(l, "-"):
			scan(l[1:], orFile(oldFile, newFile), oldLine)
			oldLine++
		case strings.HasPrefix(l, " "):
			scan(l[1:], orFile(newFile, oldFile), newLine)
			newLine++
			oldLine++
		}
	}
	return out
}

// orFile devuelve a si no está vacía; si no, b. Así un aviso nunca se pierde
// por no conocer la ruta de un lado del diff.
func orFile(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
