package fold

import (
	"strings"
	"unicode/utf8"
)

// Incremental accounting (§20.7). A streamed entity grows by small pieces; measuring it whole after each
// would cost time and memory quadratic in its length. These keep what each piece changes exact: RFC 8785
// escapes each code point on its own, so appending text to a string grows its canonical form by exactly
// the appended text's escaped length, and appending an entry to a list by the entry's canonical size and a
// comma. Everything else is still measured whole when settled; at the end of every conformance vector the
// recorded sizes equal the full measure (fold tests).

// fieldKey names one list field of one entity.
type fieldKey struct {
	r     Ref
	field string
}

// listSize is a list's entry count and canonical size as last known.
type listSize struct {
	n     int
	bytes int64
}

// partKey names the text of one content entry: the entity, the list, the entry's index, and whether it is
// a reasoning text.
type partKey struct {
	r         Ref
	field     string
	index     int
	reasoning bool
}

// escLen is a string's length inside its RFC 8785 form, without the quotes (jcs.writeString).
func escLen(s string) int64 {
	n := int64(0)
	for i := 0; i < len(s); {
		c, w := utf8.DecodeRuneInString(s[i:])
		i += w
		switch {
		case c == '"' || c == '\\' || c == '\b' || c == '\f' || c == '\n' || c == '\r' || c == '\t':
			n += 2
		case c < 0x20:
			n += 6
		default:
			n += int64(utf8.RuneLen(c)) // an invalid byte is written as U+FFFD, three bytes, as jcs does
		}
	}
	return n
}

// listOf returns the size of an entity's list field, measuring it whole only when its count is not the one
// last recorded (another path changed it).
func (f *Folder) listOf(r Ref, field string, items []any) *listSize {
	k := fieldKey{r, field}
	s := f.lists[k]
	if s == nil || s.n != len(items) {
		s = &listSize{n: len(items), bytes: 2}
		if len(items) > 0 {
			s.bytes = canonicalSize(items)
		}
		f.lists[k] = s
		if int64(len(f.lists)) > f.lim.LiveEntities*4 {
			f.lists = map[fieldKey]*listSize{k: s} // a cache: kept within a bound, rebuilt on need
		}
	}
	return s
}

// forget drops what is kept for an entity's field: another path replaced or removed it.
func (f *Folder) forget(r Ref, field string) {
	delete(f.lists, fieldKey{r, field})
}

// appendText appends to a text held at key, through a buffer that grows in place, and returns the text: the
// string written back shares the buffer, so no append copies what came before.
func (f *Folder) appendText(k partKey, cur, add string) string {
	b := f.builders[k]
	if b == nil || b.Len() != len(cur) || b.String() != cur {
		b = &strings.Builder{}
		b.WriteString(cur)
		if int64(len(f.builders)) >= f.lim.LiveEntities {
			f.builders = map[partKey]*strings.Builder{} // buffers of finished texts are not needed again
		}
		f.builders[k] = b
	}
	b.WriteString(add)
	return b.String()
}

// track keeps the live set as an entity's status changes (§20.5).
func (f *Folder) track(r Ref, e obj) {
	if live(r.Kind, e) {
		f.live[r] = true
	} else {
		delete(f.live, r)
	}
}

// settleBy accounts a change whose size is known: an entity grown by delta bytes in canonical form.
func (f *Folder) settleBy(r Ref, e obj, created bool, delta int) {
	if f.ents[r.Kind][r.ID] == nil {
		return
	}
	if delta != 0 || created {
		f.note(r) // an incremental change of no size changed nothing: a late chunk, say
	}
	f.sizes[r] += delta
	f.total += delta
	f.track(r, e)
	if created && f.live[r] {
		f.keepLive(r)
	}
	f.enforce()
}
