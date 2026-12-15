package orchestrator

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"blackfactory/approver"
	"blackfactory/brain"
	"blackfactory/pkg/bfcore"
)

const (
	// PendingDocPath es la lista compartida de notas P2/P3 de tareas aprobadas.
	PendingDocPath   = "wiki/bf-pendientes.md"
	pendingDocTitle  = "Pendientes de Black Factory"
	pendingDataFence = "```json bf-pendientes"
	pendingOpen      = "abierto"
	pendingClosed    = "cerrado"
)

// Pending conserva la nota original y, cuando se cierra, la evidencia del autor.
type Pending struct {
	ID        string   `json:"id"`
	Key       string   `json:"key"`
	Project   string   `json:"project"`
	Task      string   `json:"task"`
	WorkItem  string   `json:"work_item"`
	File      string   `json:"file"`
	Finding   string   `json:"finding"`
	Severity  string   `json:"severity"`
	Line      int      `json:"line"`
	Summary   string   `json:"summary"`
	Reviewers []string `json:"reviewers"`
	OpenedAt  string   `json:"opened_at"`
	Status    string   `json:"status"`
	ClosedAt  string   `json:"closed_at,omitempty"`
	ClosedBy  string   `json:"closed_by,omitempty"`
	Evidence  string   `json:"evidence,omitempty"`
}

// La lista siempre conserva el orden de alta, incluidos los cerrados.
func pendingID(index int) string { return fmt.Sprintf("P-%03d", index+1) }

// loadPending devuelve nil solo si el documento aún no existe.
func loadPending(vault string) ([]Pending, error) {
	if strings.TrimSpace(vault) == "" {
		return nil, errors.New("pendientes: falta la bóveda de 0_Brain (--vault)")
	}
	raw, err := os.ReadFile(filepath.Join(vault, PendingDocPath))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	doc := strings.ReplaceAll(string(raw), "\r\n", "\n")
	_, rest, ok := strings.Cut("\n"+doc, "\n"+pendingDataFence+"\n")
	if !ok {
		return nil, fmt.Errorf("%s: falta el bloque de datos %q", PendingDocPath, pendingDataFence)
	}
	data, _, ok := strings.Cut(rest+"\n", "\n```\n")
	if !ok {
		return nil, fmt.Errorf("%s: el bloque de datos no está cerrado", PendingDocPath)
	}
	var rows []Pending
	if err := json.Unmarshal([]byte(data), &rows); err != nil {
		return nil, fmt.Errorf("%s: %w", PendingDocPath, err)
	}
	if rows == nil {
		return nil, fmt.Errorf("%s: se esperaba una lista de pendientes", PendingDocPath)
	}
	seen := make(map[string]bool, len(rows))
	for i, p := range rows {
		if p.ID != pendingID(i) || p.Key == "" || seen[p.Key] || (p.Status != pendingOpen && p.Status != pendingClosed) {
			return nil, fmt.Errorf("%s: pendiente inválido en la posición %d", PendingDocPath, i+1)
		}
		seen[p.Key] = true
	}
	return rows, nil
}

func renderPendingDoc(rows []Pending) (string, error) {
	data, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# " + pendingDocTitle + "\n\n")
	b.WriteString("Mantenido por bf (no editar a mano: usa bf pendientes --close P-NNN …)\n\n")
	b.WriteString("## Abiertos\n\n| ID | Sev. | Proyecto | Tarea | Ubicación | Resumen | Abierto |\n|---|---|---|---|---|---|---|\n")
	esc := strings.NewReplacer("|", "\\|", "\r", " ", "\n", " ").Replace
	for _, p := range rows {
		if p.Status == pendingOpen {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s:%d | %s | %s |\n",
				p.ID, p.Severity, esc(p.Project), esc(p.Task), esc(p.File), p.Line, esc(p.Summary), p.OpenedAt)
		}
	}
	b.WriteString("\n## Cerrados\n\n| ID | Sev. | Tarea | Cerrado | Por | Evidencia |\n|---|---|---|---|---|---|\n")
	for _, p := range rows {
		if p.Status == pendingClosed {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n",
				p.ID, p.Severity, esc(p.Task), p.ClosedAt, esc(p.ClosedBy), esc(p.Evidence))
		}
	}
	b.WriteString("\n## Datos\n\n" + pendingDataFence + "\n")
	b.Write(data)
	b.WriteString("\n```\n")
	return b.String(), nil
}

// updatePending serializa el ciclo completo de lectura, modificación y escritura.
// El cerrojo es distinto de .brain.lock, que toma ApplyUpdate por su cuenta.
func updatePending(vault string, change func([]Pending) ([]Pending, error)) (int, error) {
	if strings.TrimSpace(vault) == "" {
		return 0, errors.New("pendientes: falta la bóveda de 0_Brain (--vault)")
	}
	lock, err := bfcore.AcquireFileLock(filepath.Join(vault, ".bf-pendientes.lock"), 5*time.Second)
	if err != nil {
		return 0, err
	}
	defer lock.Unlock()
	before, err := loadPending(vault)
	if err != nil {
		return 0, err
	}
	rows, err := change(slices.Clone(before))
	if err != nil || reflect.DeepEqual(before, rows) {
		return 0, err
	}
	body, err := renderPendingDoc(rows)
	if err != nil {
		return 0, err
	}
	prop, err := brain.ProposeUpdate(vault, brain.ProposeRequest{
		TargetPath: PendingDocPath,
		Title:      pendingDocTitle,
		DocType:    "wiki",
		Project:    "black-factory",
		Tags:       []string{"bf", "pendientes"},
		AuthorRole: "Orchestrator",
		Reason:     "bf pendientes",
		Content:    body,
	})
	if err != nil {
		return 0, fmt.Errorf("proponiendo %s: %w", PendingDocPath, err)
	}
	// Un escritor de otro documento puede tener ocupada la bóveda brevemente.
	deadline := time.Now().Add(time.Second)
	for {
		_, err = brain.ApplyUpdate(vault, brain.ApplyOptions{ProposalPath: prop.ProposalPath})
		if !errors.Is(err, brain.ErrVaultLocked) || time.Now().After(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if errors.Is(err, brain.ErrNoOpUpdate) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("aplicando %s: %w", PendingDocPath, err)
	}
	return len(rows) - len(before), nil
}

// Se redacta antes de recortar para no dejar un secreto parcial en el límite.
func pendingText(s string) string {
	r := []rune(bfcore.RedactAllG4(s))
	return string(r[:min(300, len(r))])
}

// RecordPending incorpora las notas P2/P3 de una tarea aprobada y devuelve
// cuántas añadió. Una nota ya cerrada tampoco se vuelve a importar.
func RecordPending(vault, project, taskDir, workItem string, now time.Time) (int, error) {
	raw, err := os.ReadFile(filepath.Join(taskDir, "cycle", "decision.json"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var d approver.Decision
	if err := json.Unmarshal(raw, &d); err != nil {
		return 0, fmt.Errorf("cycle/decision.json: %w", err)
	}
	if d.Verdict != approver.VerdictApprove {
		return 0, nil
	}
	// En proyectos beta también puede haber P1 informativas.
	notes := slices.DeleteFunc(d.Notes, func(note approver.Item) bool {
		return note.Severity != "P2" && note.Severity != "P3"
	})
	if len(notes) == 0 {
		return 0, nil
	}
	task := filepath.Base(taskDir)
	if workItem != "" {
		workItem = filepath.Base(workItem)
	}
	return updatePending(vault, func(rows []Pending) ([]Pending, error) {
		seen := make(map[string]bool, len(rows))
		for _, p := range rows {
			seen[p.Key] = true
		}
		for _, note := range notes {
			if note.ID == "" {
				return nil, fmt.Errorf("cycle/decision.json: nota %s sin identificador", note.Severity)
			}
			key := project + "/" + task + "/" + note.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			rows = append(rows, Pending{
				ID: pendingID(len(rows)), Key: key, Project: project, Task: task, WorkItem: workItem,
				File: bfcore.RedactAllG4(note.File), Finding: note.ID, Severity: note.Severity,
				Line: note.Line, Summary: pendingText(note.Summary), Reviewers: note.Reviewers,
				OpenedAt: now.Format(time.DateOnly), Status: pendingOpen,
			})
		}
		return rows, nil
	})
}

// ClosePending registra el cierre explícito de un pendiente abierto.
func ClosePending(vault, id, by, evidence string, now time.Time) error {
	by, evidence = strings.TrimSpace(by), strings.TrimSpace(evidence)
	if by == "" || evidence == "" {
		return errors.New("el cierre requiere --by y --evidence")
	}
	_, err := updatePending(vault, func(rows []Pending) ([]Pending, error) {
		for i := range rows {
			p := &rows[i]
			if p.ID != id {
				continue
			}
			if p.Status == pendingClosed {
				return nil, fmt.Errorf("el pendiente %s ya está cerrado", id)
			}
			p.Status = pendingClosed
			p.ClosedAt = now.Format(time.DateOnly)
			p.ClosedBy = bfcore.RedactAllG4(by)
			p.Evidence = pendingText(evidence)
			return rows, nil
		}
		return nil, fmt.Errorf("no existe el pendiente %s", id)
	})
	return err
}

// ListOpenPending lista los abiertos en orden de alta.
func ListOpenPending(vault string) ([]Pending, error) {
	rows, err := loadPending(vault)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(p Pending) bool { return p.Status == pendingClosed }), nil
}

// CountOpenPending distingue una lista sin abiertos de un documento inexistente.
func CountOpenPending(vault string) (count int, exists bool, err error) {
	rows, err := ListOpenPending(vault)
	return len(rows), rows != nil, err
}
