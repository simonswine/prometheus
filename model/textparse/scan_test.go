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
	"math/rand/v2"
	"strconv"
	"testing"
)

func TestIndexPromDelim4(t *testing.T) {
	t.Parallel()

	r := rand.New(rand.NewPCG(1, 2))
	for n := range 130 {
		for range 100 {
			b := make([]byte, n)
			for i := range b {
				b[i] = byte(r.IntN(256))
			}
			c0, c1, c2, c3 := byte(r.IntN(256)), byte(r.IntN(256)), byte(r.IntN(256)), byte(r.IntN(256))
			want := indexPromDelim4Reference(b, c0, c1, c2, c3)
			if got := indexPromDelim4SWAR(b, c0, c1, c2, c3); got != want {
				t.Fatalf("SWAR index for %x and %x: got %d, want %d", b, []byte{c0, c1, c2, c3}, got, want)
			}
			if got := indexPromDelim4(b, c0, c1, c2, c3); got != want {
				t.Fatalf("index for %x and %x: got %d, want %d", b, []byte{c0, c1, c2, c3}, got, want)
			}
		}
	}
}

func indexPromDelim4Reference(b []byte, c0, c1, c2, c3 byte) int {
	for i, c := range b {
		if c == c0 || c == c1 || c == c2 || c == c3 {
			return i
		}
	}
	return -1
}

// TestScanPromLabelSection compares the selected and the portable label
// section scanners against a byte-by-byte reference across random windows,
// every start position, and every incoming quote and escape state.
func TestScanPromLabelSection(t *testing.T) {
	t.Parallel()

	alphabet := []byte(`ab"\}` + "\n")
	r := rand.New(rand.NewPCG(3, 4))
	for n := range 140 {
		window := make([]byte, n)
		for i := range window {
			window[i] = alphabet[r.IntN(len(alphabet))]
		}
		for pos := 0; pos <= n; pos++ {
			for _, inQuote := range []bool{false, true} {
				for _, escaped := range []bool{false, true} {
					if escaped && !inQuote {
						continue
					}
					wantPos, wantQuotes, wantInQuote, wantEscaped, wantTerm := scanPromLabelSectionReference(window, pos, inQuote, escaped, nil)
					for _, impl := range []struct {
						name string
						scan func([]byte, int, bool, bool, []int) (int, []int, bool, bool, byte)
					}{
						{name: "selected", scan: scanPromLabelSection},
						{name: "generic", scan: scanPromLabelSectionGeneric},
					} {
						gotPos, gotQuotes, gotInQuote, gotEscaped, gotTerm := impl.scan(window, pos, inQuote, escaped, nil)
						if gotPos != wantPos || gotInQuote != wantInQuote || gotEscaped != wantEscaped || gotTerm != wantTerm || !equalInts(gotQuotes, wantQuotes) {
							t.Fatalf("%s(%q, %d, %v, %v): got (%d, %v, %v, %v, %q), want (%d, %v, %v, %v, %q)",
								impl.name, window, pos, inQuote, escaped,
								gotPos, gotQuotes, gotInQuote, gotEscaped, gotTerm,
								wantPos, wantQuotes, wantInQuote, wantEscaped, wantTerm)
						}
					}
				}
			}
		}
	}
}

func scanPromLabelSectionReference(window []byte, pos int, inQuote, escaped bool, quotes []int) (int, []int, bool, bool, byte) {
	for pos < len(window) {
		b := window[pos]
		if inQuote {
			switch {
			case escaped:
				escaped = false
			case b == '\\':
				escaped = true
			case b == '"':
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
		case '}':
			return pos + 1, quotes, false, false, '}'
		case '\n':
			return pos, quotes, false, false, '\n'
		}
		pos++
	}
	return pos, quotes, inQuote, escaped, 0
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func BenchmarkIndexPromDelim4(b *testing.B) {
	for _, size := range []int{16, 64, 256, 1024} {
		data := make([]byte, size)
		for i := range data {
			data[i] = 'a'
		}
		data[len(data)-1] = '"'
		b.Run("SWAR/size="+itoa(size), func(b *testing.B) {
			b.SetBytes(int64(len(data)))
			for b.Loop() {
				if indexPromDelim4SWAR(data, '"', '}', '\n', '\\') < 0 {
					b.Fatal("delimiter not found")
				}
			}
		})
		b.Run("scalar/size="+itoa(size), func(b *testing.B) {
			b.SetBytes(int64(len(data)))
			for b.Loop() {
				if indexPromDelim4Reference(data, '"', '}', '\n', '\\') < 0 {
					b.Fatal("delimiter not found")
				}
			}
		})
		b.Run("selected/size="+itoa(size), func(b *testing.B) {
			b.SetBytes(int64(len(data)))
			for b.Loop() {
				if indexPromDelim4(data, '"', '}', '\n', '\\') < 0 {
					b.Fatal("delimiter not found")
				}
			}
		})
	}
}

func itoa(i int) string {
	return strconv.Itoa(i)
}
