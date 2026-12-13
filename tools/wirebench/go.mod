module github.com/Bowl42/agentwire/tools/wirebench

go 1.27.5

replace github.com/Bowl42/agentwire => ../..

require (
	github.com/Bowl42/agentwire v0.0.0-00010101000000-000000000000
	github.com/bufbuild/protocompile v0.14.1
	github.com/klauspost/compress v1.20.5
	google.golang.org/protobuf v1.36.12
)

require (
	github.com/Bowl42/modelwire v0.4.0 // indirect
	golang.org/x/sync v0.8.0 // indirect
)
