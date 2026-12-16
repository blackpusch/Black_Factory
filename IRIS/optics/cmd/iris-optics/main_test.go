package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	if code := run([]string{"ink", "../../testdata/ink_720"}, &out, &errOut); code != 0 {
		t.Fatalf("ink: %d %s", code, errOut.String())
	}
	var res struct{ Nodes []map[string]any }
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || len(res.Nodes) != 30 {
		t.Fatalf("salida: %v %d", err, len(res.Nodes))
	}
	for _, args := range [][]string{
		{"grid", "../../testdata/ink_720", "--base", "8"},
		{"phi", "../../testdata/ink_720"},
		{"ssim", "../../testdata/ssim_desp/a.png", "../../testdata/ssim_desp/b.png"},
		{"diff", "../../testdata/ssim_desp/a.png", "../../testdata/ssim_desp/b.png", "--thr", "40"},
		{"dna", "build", "../../testdata/ink_720"},
	} {
		out.Reset()
		if code := run(args, &out, &errOut); code != 0 || !json.Valid(out.Bytes()) {
			t.Errorf("%v: %d %s", args, code, errOut.String())
		}
	}
	for _, args := range [][]string{{}, {"ink"}, {"nada", "x"}, {"dna", "build"}, {"ssim", "a.png"}} {
		if code := run(args, &out, &errOut); code != 2 {
			t.Errorf("%v: uso incorrecto debe salir con 2, salió %d", args, code)
		}
	}
	errOut.Reset()
	if code := run([]string{"ink", "../../testdata/no-existe"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "captura inválida") {
		t.Errorf("captura inválida: %d %s", code, errOut.String())
	}
	if code := run([]string{"grid", "../../testdata/ink_720", "--base", "5"}, &out, &errOut); code != 1 {
		t.Errorf("base 5: %d", code)
	}
}
