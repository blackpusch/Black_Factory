package orchestrator

// request_check.go: comprobación determinista de un pedido antes de bf run
// (bf check --request-file). No llama a ningún agente: aplica al texto las
// mismas reglas que harán fallar el triaje o el FTD, para descubrirlo gratis.

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"blackfactory/pkg/bfcore"

	intake "blackfactory/intake"
)

// UncoveredTestHit señala una prueba fuera de las rutas del pedido que contiene literales citados.
type UncoveredTestHit struct {
	File   string   `json:"file"`
	Tokens []string `json:"tokens"`
}

// RequestCheck es el resultado de CheckRequest.
type RequestCheck struct {
	Lines          int                    `json:"lines"`
	G4             []bfcore.G4Finding     `json:"g4,omitempty"`
	Paths          []string               `json:"paths,omitempty"`       // Rutas relativas mencionadas en el texto.
	PathIssues     []bfcore.RepoPathIssue `json:"path_issues,omitempty"` // Las que el triaje rechazaría.
	PathsSkip      string                 `json:"paths_skipped,omitempty"`
	RiskZones      []string               `json:"risk_zones,omitempty"`
	ZonePaths      map[string][]string    `json:"risk_zone_paths,omitempty"` // Zona → rutas mencionadas que la tocan.
	ZonesSkip      string                 `json:"risk_zones_skipped,omitempty"`
	Headings       []int                  `json:"headings,omitempty"` // Líneas que empiezan por «## ».
	UncoveredTests []UncoveredTestHit     `json:"uncovered_tests,omitempty"`
}

// Errors cuenta lo que hará fallar la corrida: G4, rutas inválidas o pedido vacío.
func (c RequestCheck) Errors() int {
	n := len(c.G4) + len(c.PathIssues)
	if c.Lines == 0 {
		n++
	}
	return n
}

// reRequestPath busca rutas relativas con al menos una barra que terminan en
// barra (directorio) o en un nombre con extensión (archivo). Descarta así
// prosa como «http/https» o «TLS/IPv6».
var reRequestPath = regexp.MustCompile(`(?:^|[\s"'«(\x60\[,;])((?:[A-Za-z0-9_][A-Za-z0-9_.\-]*/)+(?:[A-Za-z0-9_\-]+(?:\.[A-Za-z0-9]+)+)?)`)

// RequestPaths extrae, sin duplicados y en orden de aparición, las rutas
// relativas que menciona el pedido. Ignora URLs y rutas absolutas o con ~/$HOME
// (G4 se encarga de las personales).
func RequestPaths(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range reRequestPath.FindAllStringSubmatchIndex(text, -1) {
		start, end := m[2], m[3]
		p := text[start:end]
		if start >= 3 && strings.HasSuffix(text[:start], "://") {
			continue
		}
		if start >= 1 && strings.ContainsAny(text[start-1:start], "/~$") {
			continue
		}
		if !strings.HasSuffix(p, "/") && path.Ext(p) == "" {
			continue
		}
		// La ruta debe acabar ahí: «http/https» no es el directorio «http/».
		if end < len(text) && strings.ContainsAny(text[end:end+1], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-/") {
			continue
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// Una sola expresión para no separar las comillas internas de un JSON entre backticks.
var reRequestLiteral = regexp.MustCompile(`"([^"\r\n]*)"|«([^»\r\n]*)»|\x60([^\x60\r\n]*)\x60`)

func requestLiterals(text string, paths []string) []string {
	seen := make(map[string]bool)
	for _, p := range paths {
		seen[p] = true
	}
	var tokens []string
	for _, m := range reRequestLiteral.FindAllStringSubmatch(text, -1) {
		token := cmp.Or(m[1], m[2], m[3])
		if seen[token] || !isRequestLiteral(token) {
			continue
		}
		seen[token] = true
		tokens = append(tokens, token)
	}
	return tokens
}

func isRequestLiteral(token string) bool {
	if n := utf8.RuneCountInString(token); n < 4 || n > 80 {
		return false
	}
	s := strings.ToLower(strings.TrimSpace(token))
	switch s {
	case "true", "false", "yes", "no", "large", "bounded", "none", "null", "json":
		return false
	}
	for _, cmd := range []string{"go test", "go vet", "gofmt", "make test"} {
		if s == cmd || strings.HasPrefix(s, cmd+" ") {
			return false
		}
	}
	alnum := 0
	for _, r := range token {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			alnum++
		}
	}
	return alnum >= 3
}

var reRequestTestFile = regexp.MustCompile(`(_test\.(go|py)|\.(test|spec)\.(js|tsx?)|^test_.*\.(py|gd))$`)

func findUncoveredTests(repo string, paths, tokens []string) []UncoveredTestHit {
	if len(tokens) == 0 {
		return nil
	}
	tree := os.DirFS(repo)
	var files []string
	// El aviso es informativo. Se omiten los archivos y directorios inaccesibles.
	_ = fs.WalkDir(tree, ".", func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return fs.SkipDir
			}
			return nil
		}
		if !reRequestTestFile.MatchString(d.Name()) {
			return nil
		}
		for _, p := range paths {
			if bfcore.MatchCoverPath(p, file) {
				return nil
			}
		}
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() && info.Size() <= 1<<20 {
			files = append(files, file)
		}
		return nil
	})

	// WalkDir ordena por directorio. Para el tope cuentan las rutas completas.
	sort.Strings(files)
	var hits []UncoveredTestHit
	for _, file := range files {
		data, err := fs.ReadFile(tree, file)
		if err != nil {
			continue
		}
		hit := UncoveredTestHit{File: file}
		for _, token := range tokens {
			if bytes.Contains(data, []byte(token)) {
				hit.Tokens = append(hit.Tokens, token)
			}
		}
		if len(hit.Tokens) > 0 {
			hits = append(hits, hit)
			if len(hits) == 10 {
				break
			}
		}
	}
	return hits
}

// BCSX-R26: Comprobación del pedido antes de bf run
// CheckRequest aplica al pedido G4, la validación de rutas del triaje (si hay
// repo) y las zonas de riesgo de la bóveda (si hay vault y proyecto).
func CheckRequest(text, repo, vault, project string) RequestCheck {
	var c RequestCheck
	trimmed := strings.TrimSpace(text)
	if trimmed != "" {
		c.Lines = strings.Count(trimmed, "\n") + 1
	}
	c.G4 = bfcore.ScanG4All(text)
	for i, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "## ") {
			c.Headings = append(c.Headings, i+1)
		}
	}
	c.Paths = RequestPaths(text)
	if repo == "" {
		c.PathsSkip = "sin --repo no se validan las rutas"
	} else if len(c.Paths) > 0 {
		c.PathIssues = bfcore.ValidateRepoCoverPaths(repo, c.Paths)
		c.UncoveredTests = findUncoveredTests(repo, c.Paths, requestLiterals(text, c.Paths))
	}
	switch {
	case vault == "" || project == "":
		c.ZonesSkip = "sin --vault y --project no se calculan las zonas de riesgo"
	case len(c.Paths) > 0:
		zones, err := intake.LoadRiskZones(vault)
		if err != nil {
			c.ZonesSkip = fmt.Sprintf("no se pudo leer risk_zones.md: %v", err)
		} else {
			c.RiskZones = intake.MatchRiskZones(zones, project, c.Paths)
			c.ZonePaths = map[string][]string{}
			for _, p := range c.Paths {
				for _, id := range intake.MatchRiskZones(zones, project, []string{p}) {
					c.ZonePaths[id] = append(c.ZonePaths[id], p)
				}
			}
		}
	}
	return c
}

// PrintRequestCheck escribe el informe legible de bf check --request-file.
func PrintRequestCheck(w io.Writer, name string, c RequestCheck) {
	fmt.Fprintf(w, "pedido: %s (%d líneas)\n", name, c.Lines)
	if c.Lines == 0 {
		fmt.Fprintln(w, "  [error] el pedido está vacío")
	}
	if len(c.G4) == 0 {
		fmt.Fprintln(w, "  G4: sin hallazgos")
	} else {
		fmt.Fprintf(w, "  G4: %d hallazgo(s); bf run los rechaza\n", len(c.G4))
		g4 := append([]bfcore.G4Finding(nil), c.G4...)
		sort.SliceStable(g4, func(i, j int) bool { return g4[i].Line < g4[j].Line })
		for _, f := range g4 {
			fmt.Fprintf(w, "  [error] línea %d: %s (%s)\n", f.Line, f.Rule, f.Message)
		}
	}
	switch {
	case c.PathsSkip != "":
		fmt.Fprintf(w, "  rutas: %d mencionada(s); %s\n", len(c.Paths), c.PathsSkip)
	case len(c.PathIssues) == 0:
		fmt.Fprintf(w, "  rutas: %d mencionada(s), todas válidas para el triaje\n", len(c.Paths))
	default:
		fmt.Fprintf(w, "  rutas: %d mencionada(s), %d que el triaje rechazaría\n", len(c.Paths), len(c.PathIssues))
		for _, issue := range c.PathIssues {
			fmt.Fprintf(w, "  [error] %s\n", issue.String())
		}
	}
	switch {
	case c.ZonesSkip != "":
		fmt.Fprintf(w, "  zonas de riesgo: %s\n", c.ZonesSkip)
	case len(c.RiskZones) == 0:
		fmt.Fprintln(w, "  zonas de riesgo: ninguna en las rutas mencionadas")
	default:
		fmt.Fprintln(w, "  zonas de riesgo de las rutas mencionadas (incluidas las que el pedido excluya; revisión humana probable si se tocan):")
		for _, id := range c.RiskZones {
			fmt.Fprintf(w, "    %s: %s\n", id, strings.Join(c.ZonePaths[id], ", "))
		}
	}
	for _, n := range c.Headings {
		fmt.Fprintf(w, "  [aviso] línea %d empieza por «## »: usa texto plano, sin encabezados Markdown\n", n)
	}
	for _, hit := range c.UncoveredTests {
		fmt.Fprintf(w, "  [aviso] prueba fuera de las rutas mencionadas contiene %s: %s (revisa si debe entrar en la lista cerrada)\n", strings.Join(hit.Tokens, ", "), hit.File)
	}
	if n := c.Errors(); n > 0 {
		fmt.Fprintf(w, "resultado: %d error(es); corrige el pedido antes de bf run\n", n)
	} else {
		fmt.Fprintln(w, "resultado: OK")
	}
}
