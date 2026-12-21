module blackfactory/orchestrator

go 1.26.0

require (
	blackfactory/approver v0.0.0
	blackfactory/brain v0.0.0
	blackfactory/builder v0.0.0
	blackfactory/intake v0.0.0
	blackfactory/pkg/bfcore v0.0.0
	blackfactory/reviewers v0.0.0
	blackfactory/riskgate v0.0.0
	blackfactory/specwriter v0.0.0
	gengiswap/ring v0.0.0
)

require (
	blackfactory/iris/optics v0.0.0 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/sys v0.49.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
	modernc.org/sqlite v1.62.0 // indirect
)

replace (
	blackfactory/approver => ../../5_Cycle_Approver/engine
	blackfactory/brain => ../../0_Brain/engine
	blackfactory/builder => ../../3_Builder/engine
	blackfactory/intake => ../../1_Intake/engine
	blackfactory/iris/optics => ../../IRIS/optics
	blackfactory/reviewers => ../../4_Revisores/engine
	blackfactory/riskgate => ../../6_Filtro_de_Riesgo/engine
	blackfactory/specwriter => ../../2_Spec_Writer/engine
	gengiswap/ring => ../../GengiSWAP/engine
)

replace blackfactory/pkg/bfcore => ../../pkg/bfcore
