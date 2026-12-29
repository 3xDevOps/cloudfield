package carry

import (
	"fmt"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Sentence says a widening rule of one capability in the person's words.
type Sentence func(Widening) string

var sentences = struct {
	sync.RWMutex
	by map[store.GrantCapability]Sentence
}{by: map[store.GrantCapability]Sentence{}}

// RegisterSentence adds the sentence of capability's widening rules; a
// second one for a capability panics.
func RegisterSentence(capability store.GrantCapability, s Sentence) {
	sentences.Lock()
	defer sentences.Unlock()
	if _, dup := sentences.by[capability]; dup {
		panic(fmt.Sprintf("carry: a second sentence for %s", capability))
	}
	sentences.by[capability] = s
}

// SentenceOf is the server sentence of w, false when its capability has
// none.
func SentenceOf(w Widening) (string, bool) {
	sentences.RLock()
	s, ok := sentences.by[w.Capability]
	sentences.RUnlock()
	if !ok {
		return "", false
	}
	return s(w), true
}
