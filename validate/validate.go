// Package validate owns the checks of the neutral form that JSON Schema cannot express: value ranges and
// byte lengths, and the configurable bounds of spec/neutral.md §20 with their defaults, hard limits and
// the relations between them. Codecs and reducers call it where input enters.
package validate

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Seq checks a log position: a decimal unsigned 64-bit integer without leading zeros (§3.1).
func Seq(s string) error {
	if s == "" || len(s) > 20 || (len(s) > 1 && s[0] == '0') {
		return fmt.Errorf("seq %q: not a decimal uint64 without leading zeros", s)
	}
	if _, err := strconv.ParseUint(s, 10, 64); err != nil {
		return fmt.Errorf("seq %q: %w", s, err)
	}
	return nil
}

// Id checks a persistent id (§2.3): n:<native> with a native id of 1 to 200 bytes of UTF-8 without
// control characters, or d:<32 lowercase base32 characters>.
func Id(s string) error {
	switch {
	case strings.HasPrefix(s, "n:"):
		v := s[2:]
		if len(v) == 0 || len(v) > 200 {
			return fmt.Errorf("id %q: native part must be 1-200 bytes, is %d", trim(s), len(v))
		}
		if !utf8.ValidString(v) {
			return fmt.Errorf("id %q: not valid UTF-8", trim(s))
		}
		for _, r := range v {
			if r < 0x20 || r == 0x7f {
				return fmt.Errorf("id %q: control character", trim(s))
			}
		}
		return nil
	case strings.HasPrefix(s, "d:"):
		v := s[2:]
		if len(v) != 32 {
			return fmt.Errorf("id %q: derived part must be 32 base32 characters", trim(s))
		}
		for i := 0; i < len(v); i++ {
			if c := v[i]; !(c >= 'a' && c <= 'z' || c >= '2' && c <= '7') {
				return fmt.Errorf("id %q: derived part is not lowercase base32", trim(s))
			}
		}
		return nil
	}
	return fmt.Errorf("id %q: neither n: nor d:", trim(s))
}

func trim(s string) string {
	if len(s) > 64 {
		return s[:64] + "..."
	}
	return s
}

// Limit is one bound: its default and its hard limit (§20.4).
type Limit struct{ Default, Hard int64 }

// Limits are the configurable bounds of §20.4 and §20.5, as effective values (§20).
type Limits struct {
	TextPart, AccumulatedContent, InlineMedia, EncodedUpdate, SemanticJSON, DisplayJSON, Output, NativeEvent int64
	ListEntries, ToolContentItems, JSONDepth, ObjectKeys, SubagentDepth                                      int64
	MemoryBudget, Tombstones, LiveEntities, LossRecords, DuplicateWindow                                     int64
}

const (
	kib = 1 << 10
	mib = 1 << 20
	gib = 1 << 30
)

// Table is the default and hard limit of each bound (§20.4, §20.5).
var Table = map[string]Limit{
	"TextPart":           {1 * mib, 16 * mib},
	"AccumulatedContent": {8 * mib, 64 * mib},
	"InlineMedia":        {8 * mib, 64 * mib},
	"EncodedUpdate":      {16 * mib, 128 * mib},
	"SemanticJSON":       {4 * mib, 64 * mib},
	"DisplayJSON":        {1 * mib, 16 * mib},
	"Output":             {1 * mib, 64 * mib},
	"NativeEvent":        {32 * mib, 256 * mib},
	"ListEntries":        {1024, 16384},
	"ToolContentItems":   {256, 4096},
	"JSONDepth":          {64, 128},
	"ObjectKeys":         {1024, 16384},
	"SubagentDepth":      {16, 64},
	"MemoryBudget":       {256 * mib, 4 * gib},
	"Tombstones":         {100000, 1000000},
	"LiveEntities":       {4096, 65536},
	"LossRecords":        {10000, 100000},
	"DuplicateWindow":    {4096, 65536},
}

// Defaults returns the default limits.
func Defaults() Limits {
	d := func(n string) int64 { return Table[n].Default }
	return Limits{
		TextPart: d("TextPart"), AccumulatedContent: d("AccumulatedContent"), InlineMedia: d("InlineMedia"),
		EncodedUpdate: d("EncodedUpdate"), SemanticJSON: d("SemanticJSON"), DisplayJSON: d("DisplayJSON"),
		Output: d("Output"), NativeEvent: d("NativeEvent"), ListEntries: d("ListEntries"),
		ToolContentItems: d("ToolContentItems"), JSONDepth: d("JSONDepth"), ObjectKeys: d("ObjectKeys"),
		SubagentDepth: d("SubagentDepth"), MemoryBudget: d("MemoryBudget"), Tombstones: d("Tombstones"),
		LiveEntities: d("LiveEntities"), LossRecords: d("LossRecords"), DuplicateWindow: d("DuplicateWindow"),
	}
}

// Check rejects a configuration with a bound outside 1..hard limit, or one that breaks a relation the
// spec states: an encoded update must hold the inline media bound in base64 plus 1 MiB (§20.4).
func (l Limits) Check() error {
	var errs []error
	for name, v := range map[string]int64{
		"TextPart": l.TextPart, "AccumulatedContent": l.AccumulatedContent, "InlineMedia": l.InlineMedia,
		"EncodedUpdate": l.EncodedUpdate, "SemanticJSON": l.SemanticJSON, "DisplayJSON": l.DisplayJSON,
		"Output": l.Output, "NativeEvent": l.NativeEvent, "ListEntries": l.ListEntries,
		"ToolContentItems": l.ToolContentItems, "JSONDepth": l.JSONDepth, "ObjectKeys": l.ObjectKeys,
		"SubagentDepth": l.SubagentDepth, "MemoryBudget": l.MemoryBudget, "Tombstones": l.Tombstones,
		"LiveEntities": l.LiveEntities, "LossRecords": l.LossRecords, "DuplicateWindow": l.DuplicateWindow,
	} {
		if hard := Table[name].Hard; v < 1 || v > hard {
			errs = append(errs, fmt.Errorf("%s = %d, outside 1..%d", name, v, hard))
		}
	}
	if need := (l.InlineMedia+2)/3*4 + mib; l.EncodedUpdate < need {
		errs = append(errs, fmt.Errorf("EncodedUpdate = %d must be at least %d: inline media in base64 plus 1 MiB", l.EncodedUpdate, need))
	}
	return errors.Join(errs...)
}

// WithOverrides returns the defaults with the named bounds replaced (Limits field names), checked.
func WithOverrides(m map[string]int64) (Limits, error) {
	l := Defaults()
	v := reflect.ValueOf(&l).Elem()
	for name, x := range m {
		f := v.FieldByName(name)
		if !f.IsValid() || f.Kind() != reflect.Int64 {
			return Limits{}, fmt.Errorf("no bound %q", name)
		}
		f.SetInt(x)
	}
	return l, l.CheckBounds()
}

// CheckBounds is Check without the relation between inline media and updates, for configurations that
// lower single bounds (tests, constrained readers) without touching media.
func (l Limits) CheckBounds() error {
	var errs []error
	v := reflect.ValueOf(l)
	for i := 0; i < v.NumField(); i++ {
		name := v.Type().Field(i).Name
		x := v.Field(i).Int()
		if hard := Table[name].Hard; x < 1 || x > hard {
			errs = append(errs, fmt.Errorf("%s = %d, outside 1..%d", name, x, hard))
		}
	}
	return errors.Join(errs...)
}
