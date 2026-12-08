package fold

import (
	"encoding/json"
	"sort"
	"strconv"
)

// atom is one item of the history before grouping: the entity and entry it came from, its role and its
// Parts. Adjacent atoms of one group (one step's output, one message, one run of tool results) form one
// model message.
type atom struct {
	ref   Ref
	part  int // -1: the whole entity
	role  string
	group string
	parts []any
	notes obj // for the message's extra.agentwire: what modelwire's Message cannot say (§16.1)
	extra obj // a whole message's own extra, as an agent stated it (a compaction's replacement)
}

type itemKey struct {
	Ref
	part int
}

type projector struct {
	f       *Folder
	reasons []Reason
	used    map[itemKey]bool
	placed  map[Ref]bool // entities that have a position (or were decided at one)
	atoms   []atom
}

func (p *projector) reason(code string, r *Ref) {
	if code == "missing_reference" && r != nil && p.f.redacted(*r) {
		return // a redacted copy left it out, which the fold already reports (§20.8)
	}
	addReason(&p.reasons, code, r, p.f.lim.LossRecords)
}

// redacted reports an entity a redacted copy left out entries of: a redacted reason names it.
func (f *Folder) redacted(r Ref) bool {
	for _, x := range f.reasons {
		if x.Code == "redacted" && x.Ref != nil && x.Ref.Kind == r.Kind && x.Ref.ID == r.ID {
			return true
		}
	}
	return false
}

func refp(r Ref) *Ref { return &r }

// byCreated orders entities by createdSeq, then by id, so ties cannot depend on map order.
func byCreated(m map[string]obj, idField string) []obj {
	out := make([]obj, 0, len(m))
	for _, e := range m {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := strconv.ParseUint(str(out[i]["createdSeq"]), 10, 64)
		b, _ := strconv.ParseUint(str(out[j]["createdSeq"]), 10, 64)
		if a != b {
			return a < b
		}
		return str(out[i][idField]) < str(out[j][idField])
	})
	return out
}

// historyRef reads a HistoryRef (or OutputRef): the full entity reference and the entry index (-1: whole).
func historyRef(v any) (Ref, int, bool) {
	m, ok := v.(obj)
	if !ok {
		return Ref{}, -1, false
	}
	r, ok := m["ref"].(obj)
	if !ok {
		return Ref{}, -1, false
	}
	part := -1
	if n, ok := m["part"].(json.Number); ok {
		i, err := strconv.Atoi(string(n))
		if err != nil || i < 0 {
			return Ref{}, -1, false
		}
		part = i
	}
	return Ref{Kind: str(r["kind"]), ID: str(r["id"]), SessionID: str(r["sessionId"]), PlanID: str(r["planId"])}, part, true
}

// local resolves a reference within this log: a reference to another session is not local.
func (p *projector) local(r Ref) (Ref, bool) {
	if r.SessionID != "" && r.SessionID != p.f.sessionID {
		return r, false
	}
	r.SessionID = ""
	return r, true
}

// project computes the model history (§16).
func (f *Folder) project() json.RawMessage {
	p := &projector{f: f, reasons: []Reason{}, used: map[itemKey]bool{}, placed: map[Ref]bool{}}
	for _, r := range f.reasons {
		p.reason(r.Code, r.Ref)
	}
	if !f.authoritative {
		p.reason("not_authoritative", nil)
	}
	out := obj{"messages": []any{}}
	if f.stopped && !f.authoritative && hasCode(f.reasons, "required_feature") {
		out["complete"], out["reasons"] = false, p.reasons
		return encode(out)
	}
	if !f.exact {
		p.reason("log_not_exact", nil)
	}
	p.incomplete(f.session, Ref{Kind: "session", ID: f.sessionID})
	if sp, ok := f.session["systemPrompt"].(obj); ok {
		var sys []any
		for _, x := range list(sp["content"]) {
			if ps, ok := p.entryParts(Ref{Kind: "session", ID: f.sessionID}, x); ok {
				sys = append(sys, ps...)
			}
		}
		out["system"] = sys
	}
	if tools, ok := f.session["tools"]; ok {
		out["tools"] = tools
	}
	steps := byCreated(f.ents["step"], "stepId")
	turns := byCreated(f.ents["turn"], "turnId")
	firstStep := map[string]string{}
	for _, s := range steps {
		if str(s["status"]) != "pending" && s["retracted"] == nil {
			if t := str(s["turnId"]); t != "" {
				if _, ok := firstStep[t]; !ok {
					firstStep[t] = str(s["stepId"])
				}
			}
		}
	}
	listed := map[Ref]bool{}
	for _, s := range steps {
		for _, in := range list(s["inputs"]) {
			if r, _, ok := historyRef(in); ok {
				if lr, ok := p.local(r); ok {
					listed[lr] = true
				}
			}
		}
	}
	prompts := map[string]string{}
	for _, t := range turns {
		p.incomplete(t, Ref{Kind: "turn", ID: str(t["turnId"])})
		pm := str(t["promptMessageId"])
		if pm == "" || listed[Ref{Kind: "message", ID: pm}] {
			continue
		}
		if s, ok := firstStep[str(t["turnId"])]; ok {
			prompts[s] = pm
		}
	}
	var pending []obj
	for _, s := range steps {
		if s["retracted"] != nil {
			continue
		}
		sid := str(s["stepId"])
		p.incomplete(s, Ref{Kind: "step", ID: sid})
		if str(s["status"]) == "pending" {
			pending = append(pending, s)
			continue
		}
		if pm, ok := prompts[sid]; ok {
			p.input(Ref{Kind: "message", ID: pm}, -1, "")
		}
		for _, in := range list(s["inputs"]) {
			p.inputRef(in, sid)
		}
		p.output(s)
	}
	pendingTurns := map[string]bool{}
	for _, s := range pending {
		pendingTurns[str(s["turnId"])] = true
		for _, in := range list(s["inputs"]) {
			p.inputRef(in, str(s["stepId"]))
		}
	}
	for _, t := range turns {
		tid := str(t["turnId"])
		if _, has := firstStep[tid]; has {
			continue
		}
		pm := str(t["promptMessageId"])
		if pm == "" || p.placed[Ref{Kind: "message", ID: pm}] {
			continue
		}
		if len(pending) > 0 && !pendingTurns[tid] {
			p.reason("unknown_order", refp(Ref{Kind: "turn", ID: tid}))
		}
		p.input(Ref{Kind: "message", ID: pm}, -1, "")
	}
	p.unpositioned()
	p.compactions()
	out["messages"] = p.messages()
	out["complete"] = len(p.reasons) == 0
	out["reasons"] = p.reasons
	if u, ok := f.unreportedContext(); ok {
		out["unreported"] = u
	}
	return encode(out)
}

// unreportedContext is the header's statement together with injected_context where the log holds an injected
// context that is not retracted, each value once, in code-point order (§16.7). ok is false when there is
// neither.
func (f *Folder) unreportedContext() ([]any, bool) {
	set := map[string]bool{}
	for _, v := range f.unreported {
		set[v] = true
	}
	ok := f.stated
	for _, x := range f.ents["injectedContext"] {
		if x["retracted"] == nil {
			set["injected_context"], ok = true, true
			break
		}
	}
	if !ok {
		return nil, false
	}
	vs := make([]string, 0, len(set))
	for v := range set {
		vs = append(vs, v)
	}
	sort.Strings(vs) // byte order of UTF-8 is code-point order
	out := make([]any, len(vs))
	for i, v := range vs {
		out[i] = v
	}
	return out, true
}

func hasCode(rs []Reason, code string) bool {
	for _, r := range rs {
		if r.Code == code {
			return true
		}
	}
	return false
}

func (p *projector) inputRef(in any, step string) {
	r, part, ok := historyRef(in)
	if !ok {
		p.f.loss("invalid", Ref{Kind: "step", ID: step})
		return
	}
	p.input(r, part, step)
}

// input places one item before the current step (§16.1, §16.2): a reference resolved whole, entered once,
// and only if eligible whatever its position.
func (p *projector) input(r Ref, part int, step string) {
	full := r
	lr, ok := p.local(r)
	if !ok {
		p.reason("missing_reference", refp(full))
		return
	}
	e := p.f.ents[lr.Kind][lr.ID]
	conflict := func() {
		if step != "" {
			p.f.loss("conflict", Ref{Kind: "step", ID: step})
		}
	}
	if lr.Kind != "message" && lr.Kind != "sessionMessage" {
		k := itemKey{lr, -1}
		if p.used[k] {
			conflict()
			return
		}
		p.used[k] = true
	} else if p.used[itemKey{lr, -1}] && part < 0 {
		conflict() // the whole message entered already
		return
	}
	p.placed[lr] = true
	if e == nil {
		p.reason("missing_reference", refp(full))
		return
	}
	if e["retracted"] != nil {
		return
	}
	switch lr.Kind {
	case "message":
		switch {
		case e["delivery"] == "prompt" || e["deliveryState"] == "delivered":
		case e["deliveryState"] == "pending" || e["deliveryState"] == "withdrawn":
			if step != "" {
				p.f.loss("conflict", Ref{Kind: "step", ID: step})
			}
			return
		default:
			p.reason("unknown_delivery", refp(lr))
			return
		}
	case "toolCall":
		if _, has := e["result"]; !has {
			if !redactedField(e, "result") { // a redacted result is reported as redacted (§20.8)
				p.reason("missing_reference", refp(full))
			}
			return
		}
		switch e["resultDelivery"] {
		case "delivered":
			if e["contextOmitted"] == true {
				return // dropped from context later: contributes nothing, without conflict (§7.5)
			}
		case "not_delivered":
			if step != "" {
				p.f.loss("conflict", Ref{Kind: "step", ID: step})
			}
			return
		default:
			p.reason("unknown_delivery", refp(lr))
			return
		}
	case "sessionMessage":
	default:
		p.reason("missing_reference", refp(full))
		return
	}
	p.incomplete(e, lr)
	switch lr.Kind {
	case "message", "sessionMessage":
		// A message's items are its entries: a whole reference names all of them, a part reference one.
		// Each entry enters once, whichever reference names it first (§16.1).
		entries := list(e["content"])
		if cc, ok := e["contextContent"]; ok && lr.Kind == "message" {
			entries = list(cc)
		}
		idx := []int{}
		if part >= 0 {
			if part >= len(entries) {
				p.reason("missing_reference", refp(full))
				return
			}
			idx = append(idx, part)
		} else {
			for i := range entries {
				idx = append(idx, i)
			}
			p.used[itemKey{lr, -1}] = true
		}
		overlap := false
		var parts []any
		for _, i := range idx {
			k := itemKey{lr, i}
			if p.used[k] {
				overlap = true
				continue
			}
			p.used[k] = true
			if ps, ok := p.entryParts(lr, entries[i]); ok {
				parts = append(parts, ps...)
			}
		}
		if overlap {
			conflict()
		}
		if len(parts) > 0 {
			p.atoms = append(p.atoms, atom{ref: lr, part: part, role: "user",
				group: "u:" + lr.Kind + ":" + lr.ID + ":" + step, parts: parts})
		}
	case "toolCall":
		p.atoms = append(p.atoms, atom{ref: lr, part: -1, role: "tool", group: "tool",
			parts: []any{obj{"type": "tool_result", "tool_result": modelResult(e)}}})
	}
}

// modelResult is a tool call's result as the model sees it: its contextResult if set, else its result (§7.5).
func modelResult(e obj) any {
	if cr, ok := e["contextResult"]; ok && cr != nil {
		return cr
	}
	return e["result"]
}

// entryParts turns one content entry into model Parts (§6.1, §16.1).
func (p *projector) entryParts(r Ref, x any) ([]any, bool) {
	m, _ := x.(obj)
	switch m["kind"] {
	case "part":
		if heldByHost(m) {
			p.reason("external_content", refp(r)) // the model saw bytes the host holds, not the log (§6.1)
			// The Part carries the digest the host fetches the bytes by, in a copy: state is not changed.
			part := copyJSON(m["part"]).(obj)
			meta, _ := m["meta"].(obj)
			aw := obj{"sha256": meta["sha256"]}
			if n, ok := meta["size"]; ok {
				aw["size"] = n
			}
			ex, _ := part["extra"].(obj)
			if ex == nil {
				ex = obj{}
			}
			own, _ := ex["agentwire"].(obj)
			for k, v := range own {
				if _, ours := aw[k]; !ours {
					aw[k] = v
				}
			}
			ex["agentwire"] = aw
			part["extra"] = ex
			return []any{part}, true
		}
		return []any{m["part"]}, true
	case "resource_link":
		switch m["delivery"] {
		case "none":
			return nil, true
		case "expanded":
			if exp, ok := m["expansion"]; ok {
				return list(exp), true
			}
		}
		p.reason("reference_delivery", refp(r))
		return nil, false
	}
	return nil, false
}

// output adds a step's output as one assistant message (§5.5, §16.1).
func (p *projector) output(s obj) {
	sid := str(s["stepId"])
	// The model of the message, else of its step: what signed reasoning or server-tool payloads in its
	// Parts are valid on (§16.1).
	notesFor := func(e obj) obj {
		n := obj{}
		if m := str(e["model"]); m != "" {
			n["model"] = m // the model that wrote the message, which its signed parts are bound to
		} else if m := str(s["model"]); m != "" {
			n["model"] = m
		}
		if str(e["status"]) == "cancelled" {
			n["stopped"] = true // cut short by a cancel and kept in context (§6.3)
		}
		return n
	}
	outs, has := s["output"]
	var refs []any
	switch {
	case has:
		refs = list(outs)
	case s["seqOrderIsModelOrder"] == true:
		var ents []struct {
			kind string
			e    obj
		}
		for _, kind := range []string{"message", "toolCall"} {
			id := map[string]string{"message": "messageId", "toolCall": "toolCallId"}[kind]
			for _, e := range byCreated(p.f.ents[kind], id) {
				if str(e["stepId"]) == sid {
					ents = append(ents, struct {
						kind string
						e    obj
					}{kind, e})
				}
			}
		}
		sort.SliceStable(ents, func(i, j int) bool {
			a, _ := strconv.ParseUint(str(ents[i].e["createdSeq"]), 10, 64)
			b, _ := strconv.ParseUint(str(ents[j].e["createdSeq"]), 10, 64)
			return a < b
		})
		for _, x := range ents {
			id := str(x.e[map[string]string{"message": "messageId", "toolCall": "toolCallId"}[x.kind]])
			refs = append(refs, obj{"ref": obj{"kind": x.kind, "id": id}})
		}
	default:
		p.reason("missing_output", refp(Ref{Kind: "step", ID: sid}))
		return
	}
	group := "s:" + sid
	for _, o := range refs {
		r, part, ok := historyRef(o)
		if !ok {
			continue
		}
		full := r
		lr, ok := p.local(r)
		if !ok {
			p.reason("missing_reference", refp(full))
			continue
		}
		e := p.f.ents[lr.Kind][lr.ID]
		if e == nil {
			p.reason("missing_reference", refp(full))
			continue
		}
		if e["retracted"] != nil {
			continue
		}
		p.incomplete(e, lr)
		switch lr.Kind {
		case "message":
			if str(e["status"]) == "cancelled" && e["cancelledKept"] != true {
				if e["cancelledKept"] == nil {
					p.reason("cancelled_content", refp(lr))
				}
				continue
			}
			entries := list(e["content"])
			if cc, ok := e["contextContent"]; ok {
				entries = list(cc) // what the model sees in place of content (§6)
			}
			if part >= 0 {
				if part >= len(entries) {
					p.reason("output_ref_out_of_range", refp(lr))
					continue
				}
				if ps, ok := p.entryParts(lr, entries[part]); ok {
					p.atoms = append(p.atoms, atom{ref: lr, part: part, role: "assistant", group: group, parts: ps, notes: notesFor(e)})
				}
				continue
			}
			for i, x := range entries {
				if ps, ok := p.entryParts(lr, x); ok {
					p.atoms = append(p.atoms, atom{ref: lr, part: i, role: "assistant", group: group, parts: ps, notes: notesFor(e)})
				}
			}
		case "toolCall":
			parts, ok := p.callParts(lr, e)
			if ok {
				p.atoms = append(p.atoms, atom{ref: lr, part: -1, role: "assistant", group: group, parts: parts, notes: notesFor(obj{})})
			}
		default:
			p.reason("missing_reference", refp(full))
		}
	}
}

// callParts restores a tool call's model Parts (§7.5): the input into Arguments, into Input for a
// freeform tool, into ServerToolCall.Input for a server tool, followed by its result Part.
func (p *projector) callParts(r Ref, e obj) ([]any, bool) {
	mp, ok := e["modelPart"].(obj)
	if !ok {
		p.reason("incomplete_entity", refp(r))
		return nil, false
	}
	part := obj{}
	for k, v := range mp {
		part[k] = v
	}
	in, hasIn := e["input"]
	switch str(mp["type"]) {
	case "server_tool_call":
		sc := obj{}
		if old, ok := mp["server_tool_call"].(obj); ok {
			for k, v := range old {
				sc[k] = v
			}
		}
		if hasIn {
			sc["input"] = in
		}
		part["server_tool_call"] = sc
		parts := []any{part}
		if rp, ok := e["modelResultPart"]; ok {
			parts = append(parts, rp)
		}
		return parts, true
	default:
		tc := obj{}
		if old, ok := mp["tool_call"].(obj); ok {
			for k, v := range old {
				tc[k] = v
			}
		}
		if hasIn {
			if tc["freeform"] == true {
				tc["input"] = in
			} else {
				tc["arguments"] = in
			}
		}
		part["tool_call"] = tc
		return []any{part}, true
	}
}

// unpositioned reports items that would contribute but have no position (§16.2, §16.6).
func (p *projector) unpositioned() {
	for _, e := range byCreated(p.f.ents["toolCall"], "toolCallId") {
		r := Ref{Kind: "toolCall", ID: str(e["toolCallId"])}
		if _, has := e["result"]; !has || p.placed[r] || e["retracted"] != nil || e["contextOmitted"] == true {
			continue
		}
		switch e["resultDelivery"] {
		case "delivered":
			p.reason("unknown_position", refp(r))
		case "not_delivered":
		default:
			p.reason("unknown_delivery", refp(r))
		}
	}
	for _, e := range byCreated(p.f.ents["message"], "messageId") {
		r := Ref{Kind: "message", ID: str(e["messageId"])}
		if p.placed[r] || e["retracted"] != nil || str(e["stepId"]) != "" {
			continue
		}
		if d := str(e["delivery"]); d != "steer" && d != "queued" {
			continue
		}
		switch e["deliveryState"] {
		case "delivered":
			p.reason("unknown_position", refp(r))
		case nil:
			p.reason("unknown_delivery", refp(r))
		}
	}
}

// find returns the indexes of the atoms a HistoryRef names: every atom of the entity, or the one entry.
func (p *projector) find(h any) []int {
	r, part, ok := historyRef(h)
	if !ok {
		return nil
	}
	lr, ok := p.local(r)
	if !ok {
		return nil
	}
	var at []int
	for i, a := range p.atoms {
		if a.ref == lr && (part < 0 || a.part == part) {
			at = append(at, i)
		}
	}
	return at
}

// compactions rebuilds the history for each completed compaction (§12).
func (p *projector) compactions() {
	for _, c := range byCreated(p.f.ents["compaction"], "compactionId") {
		if str(c["status"]) != "completed" {
			continue
		}
		cr := Ref{Kind: "compaction", ID: str(c["compactionId"])}
		p.incomplete(c, cr)
		bad := func() { p.reason("compaction_unreconstructible", refp(cr)) }
		rep, ok := c["replaces"].(obj)
		if !ok {
			bad()
			continue
		}
		through := p.find(rep["through"])
		if len(through) == 0 {
			bad()
			continue
		}
		idx := through[len(through)-1]
		var head []atom
		if replacement, ok := c["replacement"]; ok {
			for i, m := range list(replacement) {
				mm, _ := m.(obj)
				ex, _ := mm["extra"].(obj)
				head = append(head, atom{ref: cr, part: i, role: str(mm["role"]), group: "c:" + strconv.Itoa(i),
					parts: list(mm["parts"]), extra: ex})
			}
		} else {
			role := str(c["summaryRole"])
			retained, hasRet := c["retained"]
			summary, hasSum := c["summary"]
			if cs, ok := c["contextSummary"]; ok {
				summary, hasSum = cs, true // what the model sees in place of the summary (§12)
			}
			if !hasSum || role == "" || !hasRet {
				bad()
				continue
			}
			var parts []any
			for _, x := range list(summary) {
				if ps, ok := p.entryParts(cr, x); ok {
					parts = append(parts, ps...)
				}
			}
			head = append(head, atom{ref: cr, part: -1, role: role, group: "c:summary", parts: parts})
			keep := map[int]bool{}
			okAll := true
			for _, h := range list(retained) {
				at := p.find(h)
				if len(at) == 0 {
					okAll = false
					break
				}
				for _, j := range at {
					if j > idx {
						okAll = false
					}
					keep[j] = true
				}
			}
			if !okAll {
				bad()
				continue
			}
			for j := 0; j <= idx; j++ {
				if keep[j] {
					head = append(head, p.atoms[j])
				}
			}
		}
		p.atoms = append(head, p.atoms[idx+1:]...)
	}
}

// messages groups adjacent atoms of one group into model messages.
func (p *projector) messages() []any {
	out := []any{}
	prev := ""
	for _, a := range p.atoms {
		if a.group == prev && len(out) > 0 {
			m := out[len(out)-1].(obj)
			m["parts"] = append(list(m["parts"]), a.parts...)
			annotate(m, a.notes)
			continue
		}
		m := obj{"role": a.role, "parts": append([]any{}, a.parts...)}
		if a.extra != nil {
			m["extra"] = copyJSON(a.extra)
		}
		annotate(m, a.notes)
		out = append(out, m)
		prev = a.group
	}
	return out
}

// incomplete gives the reasons for an incomplete entity that contributes (§16.6): redacted for values a
// redacted copy left out (§20.8), incomplete_entity for any other cause.
func (p *projector) incomplete(e obj, r Ref) {
	if e["incomplete"] != true {
		return
	}
	redacted, other := false, false
	for _, x := range list(e["omitted"]) {
		if m, ok := x.(obj); ok && m["reason"] == "redacted" {
			redacted = true
		} else {
			other = true
		}
	}
	if redacted {
		p.reason("redacted", refp(r))
	}
	if other || !redacted {
		p.reason("incomplete_entity", refp(r))
	}
}

// redactedField reports whether a redacted copy left an entity's field out (§20.8).
func redactedField(e obj, field string) bool {
	for _, x := range list(e["omitted"]) {
		if m, ok := x.(obj); ok && m["field"] == field && m["reason"] == "redacted" {
			return true
		}
	}
	return false
}

// heldByHost reports a content entry whose media bytes the host holds outside the log, by digest (§6.1):
// a media part with no data, url or file id, whose meta gives the bytes' sha256.
func heldByHost(entry obj) bool {
	meta, _ := entry["meta"].(obj)
	if _, ok := meta["sha256"].(string); !ok {
		return false
	}
	part, _ := entry["part"].(obj)
	media, ok := part["media"].(obj)
	if !ok {
		return false
	}
	for _, k := range []string{"data", "url", "file_id"} {
		if _, has := media[k]; has {
			return false
		}
	}
	return true
}

// annotate adds a projected message's notes to its extra.agentwire: the first model named, and stopped
// if any of its items was.
func annotate(m obj, notes obj) {
	if len(notes) == 0 {
		return
	}
	ex, _ := m["extra"].(obj)
	if ex == nil {
		ex = obj{}
		m["extra"] = ex
	}
	aw, _ := ex["agentwire"].(obj)
	if aw == nil {
		aw = obj{}
		ex["agentwire"] = aw
	}
	if _, has := aw["model"]; !has {
		if v, ok := notes["model"]; ok {
			aw["model"] = v
		}
	}
	if notes["stopped"] == true {
		aw["stopped"] = true
	}
}
