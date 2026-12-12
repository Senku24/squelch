module github.com/squelch/squelch/tools/simulator

go 1.27.0

require (
	github.com/coder/websocket v1.8.16
	github.com/squelch/squelch/packages/edgekit v0.0.0
	go.yaml.in/yaml/v3 v3.0.6
)

require (
	github.com/fxamacker/cbor/v2 v2.10.0 // indirect
	github.com/x448/float16 v0.8.4 // indirect
)

replace github.com/squelch/squelch/packages/edgekit => ../../packages/edgekit
