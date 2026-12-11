package modelteam

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrVerdict is wrapped by the error Run, Do and Merge return when a lead check or review reply,
// asked again once, still holds no readable verdict, or holds more than one.
var ErrVerdict = errors.New("modelteam: lead reply holds no single verdict object")

// ErrPlan is wrapped by the error Plan and Do return when the lead's planning reply holds no usable
// plan: no single plan object, no briefs or more than Team.MaxBriefs, or a brief with no instructions.
var ErrPlan = errors.New("modelteam: lead reply holds no usable plan")

func writeBrief(sb *strings.Builder, b Brief) {
	sb.WriteString(strings.TrimSpace(b.Instructions))
	sb.WriteString("\n")
	if c := strings.TrimSpace(b.Criteria); c != "" {
		sb.WriteString("\nAcceptance criteria:\n")
		sb.WriteString(c)
		sb.WriteString("\n")
	}
}

// fence returns the tag that marks where one piece of model output starts and ends in a prompt. It is
// 128 bits of the output's own hash, so the output cannot hold the closing line that carries it: that
// would need the output to contain its own hash, which takes about 2^128 tries to find.
func fence(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

// writeData writes data between BEGIN and END lines that carry label and data's fence tag.
func writeData(sb *strings.Builder, label string, data []byte) {
	tag := fence(data)
	fmt.Fprintf(sb, "\n----- BEGIN %s [%s] -----\n", label, tag)
	sb.Write(data)
	fmt.Fprintf(sb, "\n----- END %s [%s] -----\n", label, tag)
}

// parseVerdict reads the lead's verdict: the one top-level JSON object in text that has a boolean
// "accept" key. No such object, or more than one, is ErrVerdict: a reply that quotes a verdict-shaped
// object from the worker's result alongside its own must not be read as either.
//
// Its "criteria" array is optional, but when present every entry needs a boolean "met": a verdict
// whose detail cannot be read is not read at all.
func parseVerdict(text []byte) (Verdict, error) {
	type wireCriterion struct {
		Criterion string `json:"criterion"`
		Met       *bool  `json:"met"`
		Note      string `json:"note"`
	}
	type wire struct {
		Accept   *bool           `json:"accept"`
		Feedback string          `json:"feedback"`
		Criteria []wireCriterion `json:"criteria"`
	}
	found := topLevel(text, func(w wire) bool { return w.Accept != nil })
	if len(found) != 1 {
		return Verdict{}, ErrVerdict
	}
	w := found[0]
	v := Verdict{Accept: *w.Accept, Feedback: w.Feedback}
	for _, c := range w.Criteria {
		if c.Met == nil {
			return Verdict{}, ErrVerdict
		}
		v.Criteria = append(v.Criteria, CriterionVerdict{Criterion: c.Criterion, Met: *c.Met, Note: c.Note})
	}
	return v, nil
}

// parsePlan reads the lead's plan: the one top-level JSON object in text that has a "briefs" array,
// holding 1 to maxBriefs briefs, each with instructions. Every brief inherits the goal's WorkDir.
// Anything else is ErrPlan: a plan that is too long is refused, not cut short.
func parsePlan(text []byte, goal Brief, maxBriefs int) ([]Brief, error) {
	type wireBrief struct {
		Instructions string `json:"instructions"`
		Criteria     string `json:"criteria"`
		Lead         bool   `json:"lead"`
	}
	type wire struct {
		Briefs *[]wireBrief `json:"briefs"`
	}
	found := topLevel(text, func(w wire) bool { return w.Briefs != nil })
	if len(found) != 1 {
		return nil, fmt.Errorf("%w: no single plan object", ErrPlan)
	}
	wb := *found[0].Briefs
	if len(wb) == 0 || len(wb) > maxBriefs {
		return nil, fmt.Errorf("%w: %d briefs, want 1 to %d", ErrPlan, len(wb), maxBriefs)
	}
	briefs := make([]Brief, len(wb))
	for i, w := range wb {
		if strings.TrimSpace(w.Instructions) == "" {
			return nil, fmt.Errorf("%w: brief %d has no instructions", ErrPlan, i+1)
		}
		briefs[i] = Brief{Instructions: w.Instructions, Criteria: w.Criteria, WorkDir: goal.WorkDir, LeadOnly: w.Lead}
	}
	return briefs, nil
}

// topLevel decodes every top-level JSON object in text into T and returns those that keep reports
// true for. Prose or a code fence around the objects is allowed, and an object nested in another is
// never read on its own, even when the outer object does not fit T.
//
// A brace followed by a quote or a closing brace starts what can only be meant as an object. When
// one of those fails to decode, such as a verdict whose feedback quotes another object without
// escaping it, nothing after it can be told apart from what it nests, so the whole reply is
// unreadable and topLevel returns nothing. A brace in prose, such as "{x}", is passed over.
func topLevel[T any](text []byte, keep func(T) bool) []T {
	var found []T
	for i := 0; i < len(text); i++ {
		if text[i] != '{' {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(text[i:]))
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if meantAsObject(text[i+1:]) {
				return nil
			}
			continue // a brace in prose
		}
		i += int(dec.InputOffset()) - 1 // skip past the object
		var v T
		if json.Unmarshal(raw, &v) == nil && keep(v) {
			found = append(found, v)
		}
	}
	return found
}

// meantAsObject reports whether the text after an opening brace starts as a JSON object does: with
// a quote or a closing brace, after any white space.
func meantAsObject(rest []byte) bool {
	rest = bytes.TrimLeft(rest, " \t\r\n")
	return len(rest) > 0 && (rest[0] == '"' || rest[0] == '}')
}
