// Copyright The Prometheus Authors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//go:build goexperiment.simd && amd64

package textparse

import (
	"math/bits"

	"simd/archsimd"
)

// CPU features are resolved once so that the scanning hot paths only pay a
// predictable branch instead of repeated feature lookups.
var (
	scanHasAVX512 = archsimd.X86.AVX512()
	scanHasAVX2   = archsimd.X86.AVX2()
)

func indexPromDelim4(b []byte, c0, c1, c2, c3 byte) int {
	switch {
	case scanHasAVX512:
		return indexPromDelim4x64(b, c0, c1, c2, c3)
	case scanHasAVX2:
		return indexPromDelim4x32(b, c0, c1, c2, c3)
	default:
		return indexPromDelim4SWAR(b, c0, c1, c2, c3)
	}
}

func indexPromDelim4x64(b []byte, c0, c1, c2, c3 byte) int {
	needle0 := archsimd.BroadcastUint8x64(c0)
	needle1 := archsimd.BroadcastUint8x64(c1)
	needle2 := archsimd.BroadcastUint8x64(c2)
	needle3 := archsimd.BroadcastUint8x64(c3)
	i := 0
	for len(b) >= 64 {
		x := archsimd.LoadUint8x64Slice(b)
		match := x.Equal(needle0).Or(x.Equal(needle1)).Or(x.Equal(needle2)).Or(x.Equal(needle3)).ToBits()
		if match != 0 {
			return i + bits.TrailingZeros64(match)
		}
		b = b[64:]
		i += 64
	}
	if len(b) == 0 {
		return -1
	}
	x := archsimd.LoadUint8x64SlicePart(b)
	match := x.Equal(needle0).Or(x.Equal(needle1)).Or(x.Equal(needle2)).Or(x.Equal(needle3)).ToBits()
	// Partial loads zero-fill the vector, so a NUL needle may match padding.
	if at := bits.TrailingZeros64(match); match != 0 && at < len(b) {
		return i + at
	}
	return -1
}

func indexPromDelim4x32(b []byte, c0, c1, c2, c3 byte) int {
	needle0 := archsimd.BroadcastUint8x32(c0)
	needle1 := archsimd.BroadcastUint8x32(c1)
	needle2 := archsimd.BroadcastUint8x32(c2)
	needle3 := archsimd.BroadcastUint8x32(c3)
	i := 0
	for len(b) >= 32 {
		x := archsimd.LoadUint8x32Slice(b)
		match := x.Equal(needle0).Or(x.Equal(needle1)).Or(x.Equal(needle2)).Or(x.Equal(needle3)).ToBits()
		if match != 0 {
			return i + bits.TrailingZeros32(match)
		}
		b = b[32:]
		i += 32
	}
	if len(b) == 0 {
		return -1
	}
	x := archsimd.LoadUint8x32SlicePart(b)
	match := x.Equal(needle0).Or(x.Equal(needle1)).Or(x.Equal(needle2)).Or(x.Equal(needle3)).ToBits()
	// Partial loads zero-fill the vector, so a NUL needle may match padding.
	if at := bits.TrailingZeros32(match); match != 0 && at < len(b) {
		return i + at
	}
	return -1
}

// scanPromLabelSection scans the label section with 64-byte vectorized
// classification. Every block is loaded and classified exactly once into
// per-state bitmasks, and the quote state machine then iterates the set bits
// without reloading input bytes. See Lemire, "Scanning HTML at Tens of
// Gigabytes per Second on ARM Processors" (arXiv:2503.01662), section 4.3.
//
// Its contract is documented on scanPromLabelSectionGeneric.
func scanPromLabelSection(window []byte, pos int, inQuote, escaped bool, quotes []int) (int, []int, bool, bool, byte) {
	if !scanHasAVX512 {
		return scanPromLabelSectionGeneric(window, pos, inQuote, escaped, quotes)
	}

	needleQuote := archsimd.BroadcastUint8x64('"')
	needleBackslash := archsimd.BroadcastUint8x64('\\')
	needleBrace := archsimd.BroadcastUint8x64('}')
	needleNewline := archsimd.BroadcastUint8x64('\n')

	for pos < len(window) {
		blockStart := pos
		blockLen := len(window) - blockStart
		var x archsimd.Uint8x64
		if blockLen >= 64 {
			blockLen = 64
			x = archsimd.LoadUint8x64Slice(window[blockStart:])
		} else {
			// Loading a partial block zero-fills the vector; the padding
			// cannot match because no delimiter is a NUL byte.
			x = archsimd.LoadUint8x64SlicePart(window[blockStart:])
		}
		maskQuote := x.Equal(needleQuote).ToBits()
		maskOutside := maskQuote | x.Equal(needleBrace).ToBits() | x.Equal(needleNewline).ToBits()
		maskInside := maskQuote | x.Equal(needleBackslash).ToBits()

		for pos-blockStart < blockLen {
			if inQuote && escaped {
				escaped = false
				pos++
				continue
			}
			match := maskOutside
			if inQuote {
				match = maskInside
			}
			match &= ^uint64(0) << uint(pos-blockStart)
			if match == 0 {
				pos = blockStart + blockLen
				break
			}
			pos = blockStart + bits.TrailingZeros64(match)
			b := window[pos]
			if inQuote {
				if b == '\\' {
					escaped = true
				} else {
					quotes = append(quotes, pos)
					inQuote = false
				}
				pos++
				continue
			}
			switch b {
			case '"':
				quotes = append(quotes, pos)
				inQuote = true
				pos++
			case '}':
				return pos + 1, quotes, false, false, '}'
			case '\n':
				return pos, quotes, false, false, '\n'
			}
		}
	}
	return pos, quotes, inQuote, escaped, 0
}
