module blackfactory/riskgate

go 1.26.0

require (
	blackfactory/approver v0.0.0
	blackfactory/builder v0.0.0
	blackfactory/intake v0.0.0
	blackfactory/pkg/bfcore v0.0.0
	blackfactory/reviewers v0.0.0
	gengiswap/ring v0.0.0
)

require (
	blackfactory/iris/optics v0.0.0 // indirect
	blackfactory/specwriter v0.0.0 // indirect
	golang.org/x/sys v0.49.0 // indirect
)

replace (
	blackfactory/approver => ../../5_Cycle_Approver/engine
	blackfactory/builder => ../../3_Builder/engine
	blackfactory/intake => ../../1_Intake/engine
	blackfactory/iris/optics => ../../IRIS/optics
	blackfactory/reviewers => ../../4_Revisores/engine
	blackfactory/specwriter => ../../2_Spec_Writer/engine
	gengiswap/ring => ../../GengiSWAP/engine
)

replace blackfactory/pkg/bfcore => ../../pkg/bfcore
