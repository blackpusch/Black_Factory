// Comando iris-optics: mediciones ópticas deterministas de IRIS (I2) sobre
// capturas iris-capture/1. Escribe JSON por stdout; no usa red ni modelos.
//
//	iris-optics ink  <captura>
//	iris-optics grid <captura> [--base 4|8] [--tol px]
//	iris-optics phi  <captura>
//	iris-optics ssim <a.png> <b.png>
//	iris-optics diff <a.png> <b.png> [--thr n]
//	iris-optics dna build <captura>... > visual_dna.json
//	iris-optics dna compare <visual_dna.json> <captura>
//
// Códigos de salida: 0 medido, 1 error (captura inválida: IRIS no mide a
// ciegas), 2 uso incorrecto.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	optics "blackfactory/iris/optics"
)

const usage = `uso:
  iris-optics ink  <captura>
  iris-optics grid <captura> [--base 4|8] [--tol px]
  iris-optics phi  <captura>
  iris-optics ssim <a.png> <b.png>
  iris-optics diff <a.png> <b.png> [--thr n]
  iris-optics dna build <captura>...
  iris-optics dna compare <visual_dna.json> <captura>`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

type usageErr struct{}

func (usageErr) Error() string { return usage }

func run(args []string, out, errOut io.Writer) int {
	res, err := measure(args)
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		if _, ok := err.(usageErr); ok {
			return 2
		}
		return 1
	}
	e := json.NewEncoder(out)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(res); err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return 1
	}
	return 0
}

func measure(args []string) (any, error) {
	if len(args) == 0 {
		return nil, usageErr{}
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	base := fs.Int("base", 4, "base de la retícula en px lógicos")
	tol := fs.Float64("tol", 2, "casi-alineación máxima en px lógicos")
	thr := fs.Int("thr", 0, "diferencia por canal a partir de la cual un píxel cambia")
	var pos []string
	rest := args[1:]
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return nil, usageErr{}
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	need := func(n int) error {
		if len(pos) != n {
			return usageErr{}
		}
		return nil
	}
	switch args[0] {
	case "ink", "grid", "phi":
		if err := need(1); err != nil {
			return nil, err
		}
		c, err := optics.LoadCapture(pos[0])
		if err != nil {
			return nil, err
		}
		switch args[0] {
		case "ink":
			return map[string]any{"nodes": optics.Ink(c)}, nil
		case "grid":
			if *base != 4 && *base != 8 {
				return nil, fmt.Errorf("--base debe ser 4 u 8")
			}
			return optics.Grid(c, *base, *tol), nil
		default:
			return optics.PhiMetrics(c), nil
		}
	case "ssim", "diff":
		if err := need(2); err != nil {
			return nil, err
		}
		a, err := optics.LoadPNG(pos[0])
		if err != nil {
			return nil, err
		}
		b, err := optics.LoadPNG(pos[1])
		if err != nil {
			return nil, err
		}
		if args[0] == "diff" {
			return optics.Diff(a, b, *thr)
		}
		s, err := optics.SSIM(a, b)
		return map[string]float64{"ssim": s}, err
	case "dna":
		if len(pos) < 2 {
			return nil, usageErr{}
		}
		switch pos[0] {
		case "build":
			var caps []*optics.Capture
			for _, d := range pos[1:] {
				c, err := optics.LoadCapture(d)
				if err != nil {
					return nil, err
				}
				caps = append(caps, c)
			}
			return optics.BuildDNA(caps), nil
		case "compare":
			if len(pos) != 3 {
				return nil, usageErr{}
			}
			raw, err := os.ReadFile(pos[1])
			if err != nil {
				return nil, err
			}
			var d optics.DNA
			if err := json.Unmarshal(raw, &d); err != nil {
				return nil, fmt.Errorf("%s: %w", pos[1], err)
			}
			c, err := optics.LoadCapture(pos[2])
			if err != nil {
				return nil, err
			}
			return optics.CompareDNA(d, c)
		}
	}
	return nil, usageErr{}
}
