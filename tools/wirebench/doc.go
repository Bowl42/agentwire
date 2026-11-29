// Package wirebench compares the neutral log's JSON form with its protobuf wire encoding (package
// wireproto, spec/neutral.md §23) on realistic logs: sizes on the wire, raw and compressed, encode and
// decode throughput, and folding from either. It also checks the encoding against protobuf's own runtime:
// every message parses as schema/agentwire.proto describes and marshals back to the same bytes. It is its
// own module, so the protobuf, protocompile and zstd dependencies stay out of agentwire.
package wirebench
