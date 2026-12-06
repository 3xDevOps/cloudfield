package dictation

import (
	"encoding/binary"
	"math"
	"slices"
	"testing"
)

func pcmBytes(seconds float64) int { return int(seconds*SampleRate) * 2 }

func tone(seconds float64) []byte {
	b := make([]byte, pcmBytes(seconds))
	for i := range len(b) / 2 {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(int16(8000*math.Sin(2*math.Pi*440*float64(i)/SampleRate))))
	}
	return b
}

func silence(seconds float64) []byte { return make([]byte, pcmBytes(seconds)) }

func TestCutAtPause(t *testing.T) {
	if at := cutAt(slices.Concat(tone(3), silence(0.5), tone(2))); at < pcmBytes(3) || at > pcmBytes(3.5) || at%2 != 0 {
		t.Errorf("tone, silence, tone cut at %d; want inside the silence, %d to %d", at, pcmBytes(3), pcmBytes(3.5))
	}
	if at := cutAt(slices.Concat(tone(1.5), silence(0.5), tone(1.9))); at != 0 {
		t.Errorf("a 3.9 s piece cut at %d; want it left open", at)
	}
	if at := cutAt(tone(9.9)); at != 0 {
		t.Errorf("a steady 9.9 s tone cut at %d; want it left open", at)
	}
	if at := cutAt(tone(10)); at < pcmBytes(2) || at > pcmBytes(10)-searchMargin {
		t.Errorf("a steady 10 s tone cut at %d; want a cut between 2 s and 9.67 s", at)
	}
}
