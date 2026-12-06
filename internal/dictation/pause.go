package dictation

import (
	"encoding/binary"
	"math"
	"slices"
)

// The pause rule, in bytes of PCM16 at SampleRate.
const (
	frameBytes   = 640 // 20 ms
	windowFrames = 15  // 0.3 s
	minPiece     = 4 * SampleRate * 2
	maxPiece     = 10 * SampleRate * 2
	searchStart  = 2 * SampleRate * 2
	searchMargin = SampleRate * 2 / 3
	minDecode    = SampleRate * 2 / 4
	padPiece     = 3 * SampleRate * 2
	quietRatio   = 0.15
)

// cutAt returns where to close the open piece pcm, 0 to keep it open: the
// centre of its quietest 0.3 s from 2 s in to a third of a second before
// the earlier of its end and 10 s, when that window's mean frame RMS is
// under quietRatio of the median, or whenever the piece has reached 10 s.
func cutAt(pcm []byte) int {
	if len(pcm) < minPiece {
		return 0
	}
	frames := frameRMS(pcm[searchStart : min(len(pcm), maxPiece)-searchMargin])
	best, bestAt := math.Inf(1), 0
	for i := 0; i+windowFrames <= len(frames); i++ {
		sum := 0.0
		for _, r := range frames[i : i+windowFrames] {
			sum += r
		}
		if sum < best {
			best, bestAt = sum, i
		}
	}
	median := slices.Sorted(slices.Values(frames))[len(frames)/2]
	if best/windowFrames >= quietRatio*median && len(pcm) < maxPiece {
		return 0
	}
	return searchStart + bestAt*frameBytes + windowFrames*frameBytes/2
}

func frameRMS(pcm []byte) []float64 {
	frames := make([]float64, len(pcm)/frameBytes)
	for i := range frames {
		sum := 0.0
		for j := i * frameBytes; j < (i+1)*frameBytes; j += 2 {
			v := float64(int16(binary.LittleEndian.Uint16(pcm[j:])))
			sum += v * v
		}
		frames[i] = math.Sqrt(sum / (frameBytes / 2))
	}
	return frames
}
