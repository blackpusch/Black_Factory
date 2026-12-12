package orchestrator

// Comprobación del catálogo de modelos de cada cuenta de agy: «<binary> models»
// lista los modelos que ofrece la cuenta (no gasta tokens). bf check la usa
// para detectar, antes de gastar un intento, un modelo configurado que la
// cuenta no ofrece.

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// agyModelsTimeout es el tiempo máximo de «<binary> models».
const agyModelsTimeout = 30 * time.Second

// ParseAgyModels extrae los ids de la salida de «agy models»: una línea
// «<id><TAB><nombre>» por modelo. Ignora las líneas vacías y las que no tienen
// TAB (como «Fetching available models...»).
func ParseAgyModels(out string) []string {
	var ids []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		id, _, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// ListAgyModels ejecuta «<binary> models» (con exec.CommandContext, a través de
// commandContext, y un tiempo límite de 30 s) y devuelve la salida combinada.
func ListAgyModels(binary string) (string, error) {
	if binary == "" {
		binary = "agy"
	}
	ctx, cancel := context.WithTimeout(context.Background(), agyModelsTimeout)
	defer cancel()
	out, err := commandContext(ctx, binary, "models").CombinedOutput()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return string(out), fmt.Errorf("%s models: tiempo límite agotado tras %s", binary, agyModelsTimeout)
	}
	if err != nil {
		return string(out), fmt.Errorf("%s models: %w: %s", binary, err, tailStr(strings.TrimSpace(string(out)), 500))
	}
	return string(out), nil
}

// CheckModelCatalogs comprueba que el modelo de cada CLIAgent de agy (con
// Model no vacío) está en el catálogo de su cuenta. Llama a list una sola vez
// por binario distinto (Binary vacío cuenta como «agy»). Si list falla o su
// salida no trae ningún modelo, da un AuditWarn (no se puede comprobar); si el
// modelo no está, un AuditRisk con Provider = Name() del agente.
func CheckModelCatalogs(agents []Agent, list func(binary string) (string, error)) []AuditFinding {
	type catalog struct {
		models []string
		err    error
	}
	cache := map[string]*catalog{}
	warned := map[string]bool{}
	seen := map[string]bool{}
	var out []AuditFinding
	for _, a := range agents {
		c, ok := a.(CLIAgent)
		if !ok || c.Provider != "agy" || c.Model == "" {
			continue
		}
		name := c.Name()
		if seen[name] {
			continue
		}
		seen[name] = true
		bin := c.Binary
		if bin == "" {
			bin = "agy"
		}
		cat, ok := cache[bin]
		if !ok {
			raw, err := list(bin)
			cat = &catalog{err: err}
			if err == nil {
				cat.models = ParseAgyModels(raw)
				if len(cat.models) == 0 {
					cat.err = fmt.Errorf("la salida de «%s models» no lista ningún modelo: %s", bin, tailStr(strings.TrimSpace(raw), 300))
				}
			}
			cache[bin] = cat
		}
		base := filepath.Base(bin)
		if cat.err != nil {
			// Un solo aviso por binario: todos sus agentes comparten la causa.
			if !warned[bin] {
				warned[bin] = true
				out = append(out, AuditFinding{Provider: name, Level: AuditWarn, Item: "catalogo",
					Detail: fmt.Sprintf("no se puede comprobar el catalogo de %s: %v", base, cat.err)})
			}
			continue
		}
		found := false
		for _, m := range cat.models {
			if m == c.Model {
				found = true
				break
			}
		}
		if !found {
			out = append(out, AuditFinding{Provider: name, Level: AuditRisk, Item: "catalogo",
				Detail: fmt.Sprintf("el modelo %s no esta en el catalogo de %s (ofrece: %s)", c.Model, base, strings.Join(cat.models, ", "))})
		}
	}
	return out
}
