module blackfactory/specwriter

go 1.26.0

require (
	blackfactory/intake v0.0.0
	blackfactory/pkg/bfcore v0.0.0
)

require golang.org/x/sys v0.49.0 // indirect

replace blackfactory/intake => ../../1_Intake/engine

replace blackfactory/pkg/bfcore => ../../pkg/bfcore
