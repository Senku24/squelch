module github.com/squelch/squelch/tools/simulator

go 1.23

require github.com/squelch/squelch/packages/edgekit v0.0.0

require (
	github.com/coder/websocket v1.8.12
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/fxamacker/cbor/v2 v2.7.0 // indirect
	github.com/x448/float16 v0.8.4 // indirect
)

replace github.com/squelch/squelch/packages/edgekit => ../../packages/edgekit
