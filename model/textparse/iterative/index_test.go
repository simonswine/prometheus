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
	"math/rand"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScanStructuralBlocksMatchesScalar(t *testing.T) {
	input := make([]byte, 3*64)
	output := make([]uint64, 3)
	rng := rand.New(rand.NewSource(0))
	_, err := rng.Read(input)
	require.NoError(t, err)

	scanStructuralBlocks(input, output)
	for block := range output {
		require.Equal(t, scanStructuralBlock64Scalar(input[block*64:(block+1)*64]), output[block])
	}

	// Exercise every byte value at every position in a block. Using a
	// non-structural background makes false positives visible as well.
	input = make([]byte, 64)
	output = output[:1]
	for pos := range input {
		for value := range 256 {
			clear(input)
			input[pos] = byte(value)
			scanStructuralBlocks(input, output)
			require.Equalf(t, scanStructuralBlock64Scalar(input), output[0], "position %d, byte %#x", pos, value)
		}
	}
}

func TestStructuralIndexBoundaries(t *testing.T) {
	for _, length := range []int{0, 1, 15, 16, 31, 32, 63, 64, 65, 127, 128, 129} {
		t.Run(strconv.Itoa(length), func(t *testing.T) {
			input := make([]byte, length)
			for pos := range input {
				if pos%7 == 0 {
					input[pos] = structuralBytes[pos%len(structuralBytes)]
				} else {
					input[pos] = 'a'
				}
			}

			var idx structuralIndex
			idx.reset(input)
			for pos, c := range input {
				got := idx.structural[pos/64]&(uint64(1)<<(pos%64)) != 0
				require.Equalf(t, isStructural(c), got, "offset %d", pos)
			}
		})
	}
}

func BenchmarkStructuralIndex(b *testing.B) {
	const size = 128 << 10
	input := make([]byte, size)
	const pattern = "http_requests_total{method=\"get\",code=\"200\"} 12345\n"
	for pos := range input {
		input[pos] = pattern[pos%len(pattern)]
	}
	output := make([]uint64, len(input)/64)

	b.Run("selected", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(size)
		for b.Loop() {
			scanStructuralBlocks(input, output)
		}
	})
	b.Run("scalar", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(size)
		for b.Loop() {
			for block := range output {
				start := block * 64
				output[block] = scanStructuralBlock64Scalar(input[start : start+64])
			}
		}
	})
}

var structuralBytes = [...]byte{'\t', '\n', ' ', '"', '#', ',', '=', '\\', '{', '}'}
