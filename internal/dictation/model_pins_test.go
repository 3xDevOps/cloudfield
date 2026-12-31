//go:build dictationpins

package dictation

import (
	"io"
	"testing"
)

func TestPublishedModelPins(t *testing.T) {
	for _, model := range []artifact{modelInt8, modelFP16} {
		t.Run(model.name, func(t *testing.T) {
			if err := fetch(t.Context(), model, t.TempDir(), io.Discard); err != nil {
				t.Fatal(err)
			}
		})
	}
}
