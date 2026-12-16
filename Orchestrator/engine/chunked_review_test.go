package orchestrator

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

// Con un diff que no cabe en packet.md, cada revisor hace una pasada por
// trozo y entrega un solo informe fundido (BCSX-R25).
func TestRunChunkedReview(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("comandos POSIX en los chunks de prueba")
	}
	repo, vault, work := setup(t)
	agents, _ := mockFactory(t, "FTD", false)
	chef := agents["chef"]
	agents["chef"] = MockAgent{ID: "chef", Fam: "familia-a", Fn: func(req AgentRequest) (string, error) {
		out, err := chef.Run(context.Background(), req)
		if reChunkID.MatchString(req.Prompt) {
			for i := 0; i < 5; i++ {
				os.WriteFile(filepath.Join(req.WorkDir, "src", fmt.Sprintf("grande%d.txt", i)), bytes.Repeat([]byte(strings.Repeat("y", 99)+"\n"), 1000), 0o644)
			}
		}
		return out.Output, err
	}}
	var calls, chunked int32
	agents["reviewer:quality"] = MockAgent{ID: "quality", Fam: "familia-b", Fn: func(req AgentRequest) (string, error) {
		atomic.AddInt32(&calls, 1)
		if strings.Contains(req.Prompt, "revisa SOLO el trozo") {
			atomic.AddInt32(&chunked, 1)
		}
		if strings.Contains(req.Prompt, "el trozo 1 de") {
			return "[✅ LGTM]\n## Para la persona\n- esfuerzo: 3\n", nil
		}
		return "- [P3|9] src/a.txt:1 — detalle — nada grave", nil
	}}
	var log bytes.Buffer
	o := opts(repo, vault, work, agents, &log)
	res, err := Run(context.Background(), o)
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if calls < 2 || chunked != calls {
		t.Fatalf("pasadas %d (por trozo %d)\n%s", calls, chunked, log.String())
	}
	rep, err := os.ReadFile(filepath.Join(res.TaskDir, "review", "quality.md"))
	if err != nil || strings.Count(string(rep), "- [P3|9] src/a.txt:1") != 1 || strings.Contains(string(rep), "LGTM") || !strings.Contains(string(rep), "- esfuerzo: 3") {
		t.Fatalf("informe fundido:\n%s %v", rep, err)
	}
}
