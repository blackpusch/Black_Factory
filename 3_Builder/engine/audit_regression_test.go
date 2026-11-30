package builder

import (
	"strings"
	"testing"

	ring "gengiswap/ring"
)

func TestAuditAdjacentResplits(t *testing.T) {
	t.Parallel()
	man := Manifest{Chunks: []ManifestChunk{{ID: "A"}, {ID: "B"}}}
	state := ring.State{Replaced: []ring.Chunk{{ID: "A"}, {ID: "B"}},
		Chunks: []ring.Chunk{{ID: "A1"}, {ID: "A2"}, {ID: "B1"}, {ID: "B2"}}}
	groups, err := resolveChunks(man, state)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 || len(groups[0].chunks) != 2 || len(groups[1].chunks) != 2 {
		t.Fatal("agrupación incorrecta")
	}
}

func TestResplitLineageFromReplanEvents(t *testing.T) {
	t.Parallel()
	man := Manifest{Chunks: []ManifestChunk{{ID: "01_a"}, {ID: "02_b"}}}
	st := ring.State{
		Replaced: []ring.Chunk{{ID: "01_a"}, {ID: "02_b"}, {ID: "x2"}},
		Chunks:   []ring.Chunk{{ID: "x1"}, {ID: "y1"}, {ID: "y2"}, {ID: "z"}},
		Events: []ring.Event{
			{Kind: "REPLAN", Detail: "Chunks afectados: 01_a → x1,x2 | Motivo: m | Decidido por: autor"},
			{Kind: "REPLAN", Detail: "Chunks afectados: 02_b → z | Motivo: m | Decidido por: autor"},
			{Kind: "REPLAN", Detail: "Chunks afectados: x2 → y1,y2 | Motivo: anidado | Decidido por: autor"},
		},
	}
	g, err := resolveChunks(man, st)
	if err != nil {
		t.Fatal(err)
	}
	ids := func(r resolved) (s []string) {
		for _, c := range r.chunks {
			s = append(s, c.ID)
		}
		return
	}
	if strings.Join(ids(g[0]), ",") != "x1,y1,y2" || strings.Join(ids(g[1]), ",") != "z" {
		t.Fatalf("linaje: %v / %v", ids(g[0]), ids(g[1]))
	}
}
