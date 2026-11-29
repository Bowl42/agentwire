// Command protogen numbers the neutral form's member names and writes the protobuf mapping's .proto
// (spec/neutral.md §23). Run it from the repository root after the schemas change:
//
//	go run ./tools/protogen
//
// It appends names the schemas gained to schema/agentwire.fields, marks the ones they dropped removed,
// and writes schema/agentwire.proto. It fails, writing nothing, if the numbering file renumbers anything
// against any version of it git has.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/Bowl42/agentwire/internal/protogen"
)

const (
	fieldsFile = "schema/agentwire.fields"
	protoFile  = "schema/agentwire.proto"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "protogen:", err)
		os.Exit(1)
	}
}

func run() error {
	var docs [][]byte
	for _, f := range []string{"schema/agentwire.schema.json", "schema/modelwire-neutral.schema.json"} {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		docs = append(docs, b)
	}
	names, err := protogen.Names(docs...)
	if err != nil {
		return err
	}
	var current protogen.Numbering
	if b, err := os.ReadFile(fieldsFile); err == nil {
		if current, err = protogen.Parse(b); err != nil {
			return fmt.Errorf("%s: %w", fieldsFile, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	next := protogen.Update(current, names)
	if err := protogen.Check(next); err != nil {
		return err
	}
	history, err := protogen.History(fieldsFile)
	if err != nil {
		return err
	}
	for _, old := range history {
		if err := protogen.Compatible(old.Numbering, next); err != nil {
			return fmt.Errorf("against %s at %s: %w", fieldsFile, old.Commit, err)
		}
	}
	if err := os.WriteFile(fieldsFile, next.Format(), 0o644); err != nil {
		return err
	}
	return os.WriteFile(protoFile, protogen.Proto(next), 0o644)
}
