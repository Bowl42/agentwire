// Package codex is the Codex codec (spec/codecs.md §4). It decodes Codex's app-server protocol (the
// messages a client and the app-server exchanged) and its rollout files into neutral logs.
//
// This is the first slice, verified against a real Codex 0.172.0 driven by a synthetic model
// (tools/codexslice). It maps a turn's user messages (prompt and steer), reasoning, agent messages, shell
// calls with their results and approvals, turn and usage reports, and in a rollout the steps the model's
// responses make. Lines it does not map are kept as raw updates: those known to have no effect on the
// model history say so, the others leave the projection incomplete.
package codex

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/internal/native"
	"github.com/Bowl42/agentwire/jcs"
	"github.com/Bowl42/agentwire/validate"
)

// Name is the codec's name in neutral logs.
const Name = "codex"

// Version is this codec's version, written into log headers.
const Version = "0.1.0"

// Codec decodes Codex threads into neutral logs.
type Codec struct {
	// Namespace is the log store namespace the decoded log belongs to (spec/neutral.md §2.1); Name when empty.
	Namespace string
	// Limits bound the input and what the codec keeps (validate.Defaults when zero).
	Limits validate.Limits
}

// limits are the Limits given, checked, or the defaults when none are given.
func (c Codec) limits() (validate.Limits, error) {
	if c.Limits == (validate.Limits{}) {
		return validate.Defaults(), nil
	}
	if err := c.Limits.CheckBounds(); err != nil {
		return validate.Limits{}, fmt.Errorf("codex: limits: %w", err)
	}
	return c.Limits, nil
}

func (c Codec) namespace() string {
	if c.Namespace == "" {
		return Name
	}
	return c.Namespace
}

// Line is one app-server message as the client saw it: Dir "in" for what the client wrote, "out" for what
// Codex wrote.
type Line struct {
	Dir  string          `json:"dir"`
	Line json.RawMessage `json:"line"`
}

type obj = native.Obj

var (
	str  = native.Str
	list = native.List
	o    = native.O
)

// What each Codex version is known to send the model without reporting it, per form, with the evidence in
// spec/codecs.md §4.6. Versions not listed get no statement.
var (
	unreportedRollout = map[string][]string{"0.172.0": {"system_prompt", "tool_definitions"}}
	unreportedApp     = map[string][]string{"0.172.0": {"injected_context", "system_prompt", "tool_definitions"}}
)

// nativeID is n:<id> where the id fits, else derived from it (spec/neutral.md §2.3).
func nativeID(kind, id string) string {
	if s := "n:" + id; validate.Id(s) == nil {
		return s
	}
	return fold.DeriveID(Name, kind, id)
}

// userMessageID is a user message's id (spec/codecs.md §4.1): the client's id where it gave one, else the
// item's.
func userMessageID(clientID, itemID string) string {
	if clientID != "" {
		return nativeID("message", clientID)
	}
	return nativeID("message", itemID)
}

// header is a log's header.
func header(namespace, thread, source string, partial bool, unreported []string) obj {
	h := obj{"agentwire": 1, "namespace": namespace, "sessionId": nativeID("session", thread), "codec": Name,
		"codecVersion": Version, "source": source, "history": "exact"}
	if partial {
		h["history"] = "partial"
	}
	if unreported != nil {
		h["unreported"] = unreported
	}
	return h
}

// msTime renders epoch milliseconds as RFC 3339.
func msTime(v any) string {
	n, ok := v.(json.Number)
	if !ok {
		return ""
	}
	ms, err := n.Int64()
	if err != nil {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

// toolDetail fills a tool call's kind and detail from a call to a tool whose arguments the codec knows
// (spec/codecs.md §4.5, tool details).
func toolDetail(u obj, name string, input any) {
	in := o(input)
	switch name {
	case "exec_command", "shell_command":
		u["kind"] = "execute"
		cmd := str(in["cmd"])
		if name == "shell_command" {
			cmd = str(in["command"])
		}
		u["detail"] = obj{"type": "command", "command": cmd}
	case "shell", "local_shell":
		u["kind"] = "execute"
		d := obj{"type": "command"}
		if argv := list(in["command"]); len(argv) > 0 {
			d["argv"] = argv
		}
		u["detail"] = d
	default:
		u["kind"] = "other"
		u["detail"] = obj{"type": "tool"}
	}
}

// commandKind is a command's tool kind from its parsed actions (spec/codecs.md §4.2).
func commandKind(actions []any) string {
	if len(actions) == 0 {
		return "execute"
	}
	read, search := true, true
	for _, a := range actions {
		switch str(o(a)["type"]) {
		case "read":
			search = false
		case "listFiles", "list_files", "search":
			read = false
		default:
			read, search = false, false
		}
	}
	switch {
	case read:
		return "read"
	case search:
		return "search"
	}
	return "execute"
}

func digest(v any) string {
	c, err := jcs.Value(v)
	if err != nil {
		return ""
	}
	s := sha256.Sum256(c)
	return hex.EncodeToString(s[:])
}

// filePath turns a file: URI into its path; other values are kept.
func filePath(s string) string {
	return strings.TrimPrefix(s, "file://")
}

func itoa(n int) string { return strconv.Itoa(n) }
