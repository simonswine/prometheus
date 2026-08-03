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

const scalarNamePrefix = 16

func scanMetricNameFast(b []byte, start int) int {
	return scanASCIINameFast(b, start, true)
}

func scanLabelNameFast(b []byte, start int) int {
	return scanASCIINameFast(b, start, false)
}

func scanPromValueFast(b []byte, start int) int {
	if start >= len(b) || isPromValueDelimiter(b[start]) {
		return start
	}
	return scanPromValueContinuation(b, start)
}

func scanPromTimestampFast(b []byte, start int) int {
	if start >= len(b) || b[start] < '0' || b[start] > '9' {
		return start
	}
	return scanDigitsContinuation(b, start)
}

func scanUnescapedQuotedFast(b []byte, start int, allowNewline bool) int {
	if start >= len(b) || b[start] != '"' {
		return start
	}

	i := start + 1
	scalarEnd := min(i+scalarNamePrefix, len(b))
	for i < scalarEnd {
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
		i++
	}

	if archsimd.X86.AVX2() {
		zero := archsimd.BroadcastUint8x32(0)
		quote := archsimd.BroadcastUint8x32('"')
		backslash := archsimd.BroadcastUint8x32('\\')
		newline := archsimd.BroadcastUint8x32('\n')
		for len(b)-i >= 32 {
			v := archsimd.LoadUint8x32Slice(b[i:])
			special := v.Equal(zero).Or(v.Equal(quote)).Or(v.Equal(backslash))
			if !allowNewline {
				special = special.Or(v.Equal(newline))
			}
			if specialBits := special.ToBits(); specialBits != 0 {
				end := i + bits.TrailingZeros32(specialBits)
				if b[end] == '"' {
					return quotedEndOrFallback(b, start, end+1)
				}
				return start
			}
			i += 32
		}
	}

	for i < len(b) {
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
		i++
	}
	return start
}

func quotedEndOrFallback(b []byte, start, end int) int {
	if end < len(b) && b[end] == 0 {
		return start
	}
	return end
}

func scanNewlineFast(b []byte, start int) int {
	if start >= len(b) {
		return -1
	}

	i := start
	scalarEnd := min(i+scalarNamePrefix, len(b))
	for i < scalarEnd {
		if b[i] == '\n' {
			return i
		}
		i++
	}

	if archsimd.X86.AVX2() {
		newline := archsimd.BroadcastUint8x32('\n')
		for len(b)-i >= 32 {
			v := archsimd.LoadUint8x32Slice(b[i:])
			if matches := v.Equal(newline).ToBits(); matches != 0 {
				return i + bits.TrailingZeros32(matches)
			}
			i += 32
		}
	}

	for i < len(b) {
		if b[i] == '\n' {
			return i
		}
		i++
	}
	return -1
}

func scanASCIINameFast(b []byte, start int, allowColon bool) int {
	if start >= len(b) || !isASCIINameStart(b[start], allowColon) {
		return start
	}

	i := start + 1
	scalarEnd := min(i+scalarNamePrefix, len(b))
	for i < scalarEnd {
		if !isASCIINameContinue(b[i], allowColon) {
			return i
		}
		i++
	}

	if archsimd.X86.AVX2() {
		upperA := archsimd.BroadcastUint8x32('A')
		upperZ := archsimd.BroadcastUint8x32('Z')
		lowerA := archsimd.BroadcastUint8x32('a')
		lowerZ := archsimd.BroadcastUint8x32('z')
		digit0 := archsimd.BroadcastUint8x32('0')
		digit9 := archsimd.BroadcastUint8x32('9')
		underscore := archsimd.BroadcastUint8x32('_')
		colon := archsimd.BroadcastUint8x32(':')

		for len(b)-i >= 32 {
			v := archsimd.LoadUint8x32Slice(b[i:])
			allowed := v.GreaterEqual(upperA).And(v.LessEqual(upperZ)).
				Or(v.GreaterEqual(lowerA).And(v.LessEqual(lowerZ))).
				Or(v.GreaterEqual(digit0).And(v.LessEqual(digit9))).
				Or(v.Equal(underscore))
			if allowColon {
				allowed = allowed.Or(v.Equal(colon))
			}
			if invalid := ^allowed.ToBits(); invalid != 0 {
				return i + bits.TrailingZeros32(invalid)
			}
			i += 32
		}
	}

	for i < len(b) && isASCIINameContinue(b[i], allowColon) {
		i++
	}
	return i
}

func isASCIINameStart(c byte, allowColon bool) bool {
	return allowColon && c == ':' || c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

func isASCIINameContinue(c byte, allowColon bool) bool {
	return c >= '0' && c <= '9' || isASCIINameStart(c, allowColon)
}

func scanPromValueContinuation(b []byte, start int) int {
	i := start
	scalarEnd := min(i+scalarNamePrefix, len(b))
	for i < scalarEnd {
		if isPromValueDelimiter(b[i]) {
			return i
		}
		i++
	}

	if archsimd.X86.AVX2() {
		zero := archsimd.BroadcastUint8x32(0)
		newline := archsimd.BroadcastUint8x32('\n')
		tab := archsimd.BroadcastUint8x32('\t')
		space := archsimd.BroadcastUint8x32(' ')
		brace := archsimd.BroadcastUint8x32('{')
		for len(b)-i >= 32 {
			v := archsimd.LoadUint8x32Slice(b[i:])
			invalid := v.Equal(zero).Or(v.Equal(newline)).Or(v.Equal(tab)).Or(v.Equal(space)).Or(v.Equal(brace)).ToBits()
			if invalid != 0 {
				return i + bits.TrailingZeros32(invalid)
			}
			i += 32
		}
	}

	for i < len(b) && !isPromValueDelimiter(b[i]) {
		i++
	}
	return i
}

func scanDigitsContinuation(b []byte, start int) int {
	i := start
	scalarEnd := min(i+scalarNamePrefix, len(b))
	for i < scalarEnd {
		if b[i] < '0' || b[i] > '9' {
			return i
		}
		i++
	}

	if archsimd.X86.AVX2() {
		digit0 := archsimd.BroadcastUint8x32('0')
		digit9 := archsimd.BroadcastUint8x32('9')
		for len(b)-i >= 32 {
			v := archsimd.LoadUint8x32Slice(b[i:])
			valid := v.GreaterEqual(digit0).And(v.LessEqual(digit9)).ToBits()
			if invalid := ^valid; invalid != 0 {
				return i + bits.TrailingZeros32(invalid)
			}
			i += 32
		}
	}

	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		i++
	}
	return i
}

func isPromValueDelimiter(c byte) bool {
	return c == 0 || c == '\n' || c == '\t' || c == ' ' || c == '{'
}
