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

package iterative

import (
	"math/bits"
)

// structuralIndex stores one bit per input byte. Keeping the index separate
// from the grammar parser allows architecture-specific scanners to replace
// buildStructuralIndex without changing parsing code.
type structuralIndex struct {
	structural []uint64
}

func (idx *structuralIndex) reset(b []byte) {
	words := (len(b) + 63) / 64
	if cap(idx.structural) < words {
		idx.structural = make([]uint64, words)
	} else {
		idx.structural = idx.structural[:words]
	}

	for base := 0; base < len(b); base += 64 {
		end := min(base+64, len(b))
		var mask uint64
		for pos := base; pos < end; pos++ {
			if structuralTable[b[pos]] {
				mask |= uint64(1) << (pos - base)
			}
		}
		idx.structural[base/64] = mask
	}
}

var structuralTable = [256]bool{
	'\t': true,
	'\n': true,
	' ':  true,
	'"':  true,
	'#':  true,
	',':  true,
	'=':  true,
	'\\': true,
	'{':  true,
	'}':  true,
}

func isStructural(b byte) bool {
	return structuralTable[b]
}

func nextBit(words []uint64, from, end int) int {
	if from >= end || len(words) == 0 {
		return -1
	}
	word := from / 64
	mask := words[word] & (^uint64(0) << (from % 64))
	for {
		if mask != 0 {
			pos := word*64 + bits.TrailingZeros64(mask)
			if pos < end {
				return pos
			}
			return -1
		}
		word++
		if word >= len(words) || word*64 >= end {
			return -1
		}
		mask = words[word]
	}
}
