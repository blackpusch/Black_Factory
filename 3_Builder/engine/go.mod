module blackfactory/builder

go 1.26.0

require (
	blackfactory/intake v0.0.0
	blackfactory/pkg/bfcore v0.0.0
	blackfactory/specwriter v0.0.0
	gengiswap/ring v0.0.0
)

require golang.org/x/sys v0.49.0 // indirect

replace (
	blackfactory/intake => ../../1_Intake/engine
	blackfactory/specwriter => ../../2_Spec_Writer/engine
	gengiswap/ring => ../../GengiSWAP/engine
)

replace blackfactory/pkg/bfcore => ../../pkg/bfcore
