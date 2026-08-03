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
	"strconv"
	"strings"
	"testing"
)

func TestSIMDNameScannersMatchScalar(t *testing.T) {
	inputs := []string{
		"",
		"0invalid",
		"short=",
		":metric:name{",
		strings.Repeat("a", 15) + "=",
		strings.Repeat("a", 16) + "=",
		strings.Repeat("a", 31) + "=",
		strings.Repeat("a", 32) + "=",
		strings.Repeat("a", 127) + "=",
		strings.Repeat("a0_Z", 40) + "=",
	}
	for b := 0; b < 256; b++ {
		inputs = append(inputs, strings.Repeat("a", 64)+string([]byte{byte(b)})+"suffix")
	}

	for _, input := range inputs {
		for _, prefix := range []string{"", "!!"} {
			data := []byte(prefix + input)
			start := len(prefix)
			if got, want := scanMetricNameFast(data, start), scanASCIINameScalar(data, start, true); got != want {
				t.Fatalf("metric input %q start %d: end = %d, want %d", input, start, got, want)
			}
			if got, want := scanLabelNameFast(data, start), scanASCIINameScalar(data, start, false); got != want {
				t.Fatalf("label input %q start %d: end = %d, want %d", input, start, got, want)
			}
		}
	}
}

func TestSIMDValueScannersMatchScalar(t *testing.T) {
	inputs := []string{
		"",
		"0",
		"123.5 ",
		"NaN\n",
		strings.Repeat("1", 127) + " ",
		strings.Repeat("1.25e+10", 32) + "\n",
	}
	for b := 0; b < 256; b++ {
		inputs = append(inputs, strings.Repeat("1", 64)+string([]byte{byte(b)})+"suffix")
	}

	for _, input := range inputs {
		data := []byte(input)
		if got, want := scanPromValueFast(data, 0), scanPromValueScalar(data, 0); got != want {
			t.Fatalf("Prometheus value input %q: end = %d, want %d", input, got, want)
		}
		if got, want := scanPromTimestampFast(data, 0), scanPromTimestampScalar(data, 0); got != want {
			t.Fatalf("Prometheus timestamp input %q: end = %d, want %d", input, got, want)
		}

	}
}

func TestSIMDTextScannersMatchScalar(t *testing.T) {
	inputs := []string{
		`"short"}`,
		`"unterminated`,
		`"escaped\"quote"}`,
		"\"value\"\x00}",
		`"` + strings.Repeat("a", 127) + `"}`,
		"\"line\nline\"}",
	}
	for b := 0; b < 256; b++ {
		inputs = append(inputs, `"`+strings.Repeat("a", 64)+string([]byte{byte(b)})+`suffix"}`)
	}

	for _, input := range inputs {
		data := []byte(input)
		for _, allowNewline := range []bool{false, true} {
			if got, want := scanUnescapedQuotedFast(data, 0, allowNewline), scanUnescapedQuotedScalar(data, 0, allowNewline); got != want {
				t.Fatalf("quoted input %q allowNewline=%t: end = %d, want %d", input, allowNewline, got, want)
			}
		}
		if got, want := scanNewlineFast(data, 0), scanNewlineScalar(data, 0); got != want {
			t.Fatalf("newline input %q: end = %d, want %d", input, got, want)
		}
	}
}

func BenchmarkSIMDNameScanners(b *testing.B) {
	for _, length := range []int{16, 32, 64, 256} {
		input := []byte(strings.Repeat("metric_name0", length/12+1)[:length] + "{")
		b.Run("fast/length="+strconv.Itoa(length), func(b *testing.B) {
			b.SetBytes(int64(length))
			for b.Loop() {
				if end := scanMetricNameFast(input, 0); end != length {
					b.Fatal(end)
				}
			}
		})
		b.Run("scalar/length="+strconv.Itoa(length), func(b *testing.B) {
			b.SetBytes(int64(length))
			for b.Loop() {
				if end := scanASCIINameScalar(input, 0, true); end != length {
					b.Fatal(end)
				}
			}
		})
	}
}

func scanASCIINameScalar(b []byte, start int, allowColon bool) int {
	if start >= len(b) || !isASCIINameStart(b[start], allowColon) {
		return start
	}
	i := start + 1
	for i < len(b) && isASCIINameContinue(b[i], allowColon) {
		i++
	}
	return i
}

func scanPromValueScalar(b []byte, start int) int {
	if start >= len(b) || isPromValueDelimiter(b[start]) {
		return start
	}
	i := start
	for i < len(b) && !isPromValueDelimiter(b[i]) {
		i++
	}
	return i
}

func scanPromTimestampScalar(b []byte, start int) int {
	if start >= len(b) || b[start] < '0' || b[start] > '9' {
		return start
	}
	i := start
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		i++
	}
	return i
}

func scanUnescapedQuotedScalar(b []byte, start int, allowNewline bool) int {
	if start >= len(b) || b[start] != '"' {
		return start
	}
	for i := start + 1; i < len(b); i++ {
		switch b[i] {
		case '"':
			return quotedEndOrFallback(b, start, i+1)
		case 0, '\\':
			return start
		case '\n':
			if !allowNewline {
				return start
			}
		}
	}
	return start
}

func scanNewlineScalar(b []byte, start int) int {
	for i := start; i < len(b); i++ {
		if b[i] == '\n' {
			return i
		}
	}
	return -1
}
