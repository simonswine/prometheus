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

package textparse

import (
	"encoding/binary"
	"math/bits"
)

const (
	swarLowBits  = uint64(0x0101010101010101)
	swarHighBits = uint64(0x8080808080808080)
)

// indexPromDelim4SWAR returns the first index containing one of c0 through c3,
// or -1 when no delimiter occurs.
func indexPromDelim4SWAR(b []byte, c0, c1, c2, c3 byte) int {
	i := 0
	for len(b) >= 8 {
		x := binary.LittleEndian.Uint64(b)
		match := swarHasZero(x^swarBroadcast(c0)) |
			swarHasZero(x^swarBroadcast(c1)) |
			swarHasZero(x^swarBroadcast(c2)) |
			swarHasZero(x^swarBroadcast(c3))
		if match != 0 {
			return i + bits.TrailingZeros64(match)/8
		}
		b = b[8:]
		i += 8
	}
	for j, c := range b {
		if c == c0 || c == c1 || c == c2 || c == c3 {
			return i + j
		}
	}
	return -1
}

func swarBroadcast(c byte) uint64 { return uint64(c) * swarLowBits }

func swarHasZero(x uint64) uint64 { return (x - swarLowBits) &^ x & swarHighBits }

// scanPromLabelSectionGeneric is the portable implementation of
// scanPromLabelSection. It advances through the label section of window
// starting at pos, tracking quoted strings and backslash escapes.
//
// It appends the absolute position of every unescaped quote to quotes and
// returns the new position, the updated quote list and quote state, and the
// terminating byte: '}' with the position after it, '\n' with the position at
// it, or 0 when the window is exhausted.
//
// It scans byte by byte on purpose: structural bytes occur every few bytes in
// typical label sections, which is too dense for per-span word or vector
// searches to amortize their setup cost.
func scanPromLabelSectionGeneric(window []byte, pos int, inQuote, escaped bool, quotes []int) (int, []int, bool, bool, byte) {
	for pos < len(window) {
		b := window[pos]
		pos++
		if inQuote {
			switch {
			case escaped:
				escaped = false
			case b == '\\':
				escaped = true
			case b == '"':
				quotes = append(quotes, pos-1)
				inQuote = false
			}
			continue
		}
		switch b {
		case '"':
			quotes = append(quotes, pos-1)
			inQuote = true
		case '}':
			return pos, quotes, false, false, '}'
		case '\n':
			return pos - 1, quotes, false, false, '\n'
		}
	}
	return pos, quotes, inQuote, escaped, 0
}
