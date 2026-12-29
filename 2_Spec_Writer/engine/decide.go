package specwriter

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	intake "blackfactory/intake"
	bfcore "blackfactory/pkg/bfcore"
)

// openDecision es una decisión pendiente de «## Open decisions».
type openDecision struct {
	line           int // índice (0-based) de su línea en el archivo
	order          int // posición entre todas las decisiones, desde 1
	text           string
	notes          []string // subviñetas, tal como están escritas
	recommendation string
	missingData    bool
}

var (
	reDecisionText = regexp.MustCompile(`^\s*[-*]\s+\[([ xX])\]\s+(\S.*?)\s*$`)
	reBox          = regexp.MustCompile(`\[[ \txX]\]`)
	reHeadingMark  = regexp.MustCompile(`^(?:#{1,6}|[-*+])\s+`)
	answerMarkup   = strings.NewReplacer("<!--", "", "-->", "", " — ", " - ", " -- ", " - ", "](", "] (")
)

// Decide recorre las decisiones pendientes de una spec y pregunta por cada una:
// «sí» toma la recomendación, otro texto es la resolución y una línea vacía (o el
// fin de la entrada) la deja pendiente. Solo cambia las líneas resueltas, en su
// sitio: ni el frontmatter ni las subviñetas. Devuelve cuántas quedan. No
// aprueba la spec y se niega si ya está aprobada.
func Decide(path string, in io.Reader, out io.Writer) (pending int, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	doc, err := bfcore.ParseDocument(filepath.Base(path), string(raw))
	if err != nil {
		return 0, err
	}
	if doc.Meta.Type != TypeSpec {
		return 0, fmt.Errorf("solo se deciden specs ASDD (type=%s)", doc.Meta.Type)
	}
	if doc.Meta.Status == StatusApproved {
		return 0, errors.New("la spec ya está aprobada: sus decisiones no se cambian con spec decide")
	}
	for _, k := range []string{"approved_by", "approved_at", "approval_hash", "approval_sig", "approval_key_id"} {
		if strings.Trim(doc.Meta.Extra[k], `"' `) != "" {
			return 0, fmt.Errorf("la spec tiene datos de aprobación (%s): sus decisiones no se cambian con spec decide", k)
		}
	}

	lines := strings.Split(string(raw), "\n")
	open, total := findOpenDecisions(lines)
	pending = len(open)
	r := bufio.NewReader(in)
	for eof, i := false, 0; i < len(open) && !eof; i++ {
		d := open[i]
		fmt.Fprintf(out, "\nDecisión %d de %d: %s\n", d.order, total, printable(d.text))
		for _, n := range d.notes {
			fmt.Fprintln(out, "  "+printable(n))
		}
		for !eof {
			fmt.Fprint(out, "Respuesta («sí» = recomendación, otro texto = tu decisión, Enter = pendiente): ")
			answer, err := r.ReadString('\n')
			if err != nil {
				if !errors.Is(err, io.EOF) {
					return len(open), err
				}
				eof = true
			}
			if strings.TrimSpace(answer) == "" {
				break
			}
			resolved, err := d.resolve(lines[d.line], answer)
			if err != nil {
				fmt.Fprintln(out, "No se admite:", err)
				continue
			}
			lines[d.line] = resolved
			pending--
			break
		}
	}

	if pending < len(open) {
		// No sobrescribir cambios hechos mientras se esperaban las respuestas.
		current, err := os.ReadFile(path)
		if err != nil {
			return len(open), err
		}
		if !bytes.Equal(current, raw) {
			return len(open), errors.New("la spec cambió mientras respondías: vuelve a ejecutar spec decide")
		}
		if err := intake.WriteAtomic(path, strings.Join(lines, "\n")); err != nil {
			return len(open), err
		}
	}
	fmt.Fprintf(out, "\nquedan %d decisión(es) pendientes\n", pending)
	return pending, nil
}

// resolve devuelve la línea de la decisión ya resuelta con la respuesta.
func (d openDecision) resolve(line, answer string) (string, error) {
	resolution := ""
	switch strings.Trim(strings.ToLower(answer), " \t\r\n.") {
	case "sí", "si", "si\u0301":
		if d.missingData {
			return "", errors.New("falta un dato para seguir la recomendación; escribe tu decisión o pulsa Enter")
		}
		if resolution = cleanAnswer(d.recommendation); resolution == "" {
			return "", errors.New("esta decisión no tiene recomendación; escribe tu decisión o pulsa Enter")
		}
		resolution += " (recomendada)"
	default:
		if resolution = cleanAnswer(answer); resolution == "" {
			return "", errors.New("la respuesta no contiene texto")
		}
	}
	if found := bfcore.ScanG4All(resolution); len(found) > 0 {
		return "", errors.New(found[0].Message)
	}
	base := strings.TrimRight(line, " \t\r")
	end := ""
	if strings.HasSuffix(line, "\r") {
		end = "\r"
	}
	base = strings.Replace(base, "[ ]", "[x]", 1) + " — " + resolution
	// El gate es quien dice si una línea está resuelta.
	sec := section{lines: []string{base}, fenced: []bool{false}}
	if open, _, bad := sec.tasks(); open > 0 || bad > 0 || sec.unresolvedDependencies() > 0 {
		return "", errors.New("el gate no la reconocería como resolución; escríbela de otra forma")
	}
	return base + end, nil
}

// cleanAnswer deja un texto en una línea sin casillas, encabezados, enlaces,
// comentarios ni « — ». Repite hasta que nada cambia: quitar una marca puede
// formar otra.
func cleanAnswer(s string) string {
	for {
		next := oneLine(printable(oneLine(s)))
		next = reHeadingMark.ReplaceAllString(reBox.ReplaceAllString(next, ""), "")
		// Los espacios de los extremos permiten ver un « — » inicial o final.
		next = strings.TrimSpace(answerMarkup.Replace(" " + next + " "))
		if next == s {
			if strings.Trim(s, "-—#*+ ") == "" {
				return ""
			}
			return s
		}
		s = next
	}
}

// printable quita los caracteres de control, que podrían alterar la terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// findOpenDecisions devuelve las decisiones pendientes de la última «## Open
// decisions» y cuántas decisiones tiene en total. Los bloques citados y los
// comentarios no cuentan, igual que en parseSections.
func findOpenDecisions(lines []string) (open []openDecision, total int) {
	start := 0
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if t := strings.TrimSpace(lines[i]); t == "---" || t == "..." {
				start = i + 1
				break
			}
		}
	}
	in, fence, inComment := false, "", false
	cur := -1 // decisión pendiente a la que pertenecen las subviñetas
	for i := start; i < len(lines); i++ {
		l := lines[i]
		t := strings.TrimSpace(l)
		if fence != "" {
			if m := reFence.FindString(t); m != "" && m[0] == fence[0] && len(m) >= len(fence) && t == m {
				fence = ""
			}
			continue
		}
		if inComment || strings.HasPrefix(t, "<!--") {
			inComment = !strings.Contains(t, "-->")
			continue
		}
		if fence = fenceOpener(t); fence != "" {
			continue
		}
		if strings.HasPrefix(t, "## ") {
			if in = t == "## Open decisions"; in {
				open, total = nil, 0
			}
			cur = -1
			continue
		}
		if !in || t == "" {
			continue
		}
		if m := reDecisionText.FindStringSubmatch(l); m != nil {
			total++
			cur = -1
			if m[1] == " " {
				open = append(open, openDecision{line: i, order: total, text: m[2]})
				cur = len(open) - 1
			}
			continue
		}
		if l[0] != ' ' && l[0] != '\t' {
			cur = -1 // texto suelto: ya no es una subviñeta
		}
		if cur < 0 {
			continue
		}
		d := &open[cur]
		d.notes = append(d.notes, t)
		note := strings.TrimPrefix(t, "- ")
		if rec, ok := strings.CutPrefix(note, "Recomendación:"); ok {
			d.recommendation = strings.TrimSpace(rec)
		}
		if strings.HasPrefix(note, "Falta el dato") {
			d.missingData = true
		}
	}
	return open, total
}
