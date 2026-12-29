// Package class decides which set an action, a question or a permission
// request is in: carried (may pass alone), bring (a person is asked) or
// floor (never alone). It reads facts only through Reader and Carry.
package class

import (
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
)

// Class is what an action leads to. A higher class is stricter.
type Class uint8

const (
	Unset Class = iota // counts as Authority everywhere
	Plain
	Irreversible
	Outward
	Spend
	Teammate
	Authority
)

var names = [...]string{"authority", "plain", "irreversible", "outward", "spend", "teammate", "authority"}

func norm(c Class) Class {
	if c == Unset || c > Authority {
		return Authority
	}
	return c
}

func (c Class) String() string { return names[norm(c)] }

// Parse reads a class by its name.
func Parse(s string) (Class, error) {
	for c := Plain; c <= Authority; c++ {
		if names[c] == s {
			return c, nil
		}
	}
	return Unset, fmt.Errorf("class: %q is not plain, irreversible, outward, spend, teammate or authority", s)
}

// Max is the strictest of cs; Unset counts as Authority, and nothing is Plain.
func Max(cs ...Class) Class {
	m := Plain
	for _, c := range cs {
		m = max(m, norm(c))
	}
	return m
}

// Set holds every class a call or question was raised to, one bit per class
// above Plain, so a rule for one class cannot pass a call also raised to
// another. The empty set is Plain.
type Set uint8

func bit(c Class) Set {
	c = norm(c)
	if c == Plain {
		return 0
	}
	return 1 << (c - Irreversible)
}

func (s Set) Add(c Class) Set { return s | bit(c) }

// Has reports whether s was raised to c; Plain is the empty set.
func (s Set) Has(c Class) bool {
	if b := bit(c); b != 0 {
		return s&b != 0
	}
	return s == 0
}

func (s Set) Max() Class {
	for c := Authority; c > Plain; c-- {
		if s&bit(c) != 0 {
			return c
		}
	}
	return Plain
}

// Classes lists the classes in s, lowest first; nil for Plain.
func (s Set) Classes() []Class {
	var out []Class
	for c := Irreversible; c <= Authority; c++ {
		if s&bit(c) != 0 {
			out = append(out, c)
		}
	}
	return out
}

// Kind is the set of the plan an item falls in.
type Kind uint8

const (
	Carried Kind = iota + 1
	Bring
	KindFloor
)

// Reason is why one raise happened. Detail is typed: a close-check code, a
// member id, or a read error as returned.
type Reason struct {
	Code   reason.Reason `json:"code"`
	Detail string        `json:"detail,omitempty"`
}

// Verdict is the class of one call, question or permission request.
type Verdict struct {
	Set Set
	// PersonOnly: refused to every client but a person (Floor).
	PersonOnly bool
	// Restricted: on the restricted list, so on the floor whatever its class.
	Restricted bool
	// Reasons for each raise, in the order raised.
	Reasons []Reason
}

func (v Verdict) Max() Class { return v.Set.Max() }

func (v Verdict) Kind() Kind {
	switch m := v.Max(); {
	case v.PersonOnly || v.Restricted || m >= Teammate:
		return KindFloor
	case m >= Irreversible:
		return Bring
	}
	return Carried
}

// First is the reason named first, the zero Reason when nothing raised v.
func (v Verdict) First() Reason {
	if len(v.Reasons) == 0 {
		return Reason{}
	}
	return v.Reasons[0]
}

// Raise is the union of v and o: classes, marks and reasons. It never lowers.
func (v Verdict) Raise(o Verdict) Verdict {
	return Verdict{
		Set:        v.Set | o.Set,
		PersonOnly: v.PersonOnly || o.PersonOnly,
		Restricted: v.Restricted || o.Restricted,
		Reasons:    append(append([]Reason(nil), v.Reasons...), o.Reasons...),
	}
}

// Of is a verdict of class c for reason r. Plain is no raise, so it keeps no
// reason.
func Of(c Class, r Reason) Verdict {
	if norm(c) == Plain {
		return Verdict{}
	}
	return Verdict{Set: bit(c), Reasons: []Reason{r}}
}

// only is a person-only verdict of class c for reason r.
func only(c Class, r Reason) Verdict {
	return Verdict{Set: bit(c), PersonOnly: true, Reasons: []Reason{r}}
}
