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

#include "textflag.h"

#define CLASSIFY(input, output, scratch) \
	VAND	V30.B16, input.B16, output.B16 \
	VUSHR	$4, input.B16, scratch.B16 \
	VTBL	output.B16, [V28.B16], output.B16 \
	VTBL	scratch.B16, [V29.B16], scratch.B16 \
	VAND	scratch.B16, output.B16, output.B16 \
	VCMTST	output.B16, output.B16, output.B16

// The lookup tables assign one bit to each populated high-nibble group. A byte
// is structural exactly when its low- and high-nibble table entries intersect.
DATA ·structuralLoTable+0(SB)/8, $0x0000000002020002
DATA ·structuralLoTable+8(SB)/8, $0x0000140a10010100
GLOBL ·structuralLoTable(SB), RODATA|NOPTR, $16

DATA ·structuralHiTable+0(SB)/8, $0x1000080004020001
DATA ·structuralHiTable+8(SB)/8, $0x0000000000000000
GLOBL ·structuralHiTable(SB), RODATA|NOPTR, $16

DATA ·lowNibbleMask+0(SB)/8, $0x0f0f0f0f0f0f0f0f
DATA ·lowNibbleMask+8(SB)/8, $0x0f0f0f0f0f0f0f0f
GLOBL ·lowNibbleMask(SB), RODATA|NOPTR, $16

DATA ·bitWeights+0(SB)/8, $0x8040201008040201
DATA ·bitWeights+8(SB)/8, $0x8040201008040201
GLOBL ·bitWeights(SB), RODATA|NOPTR, $16

// func scanStructuralBlocksNEON(input, output unsafe.Pointer, blocks int)
TEXT ·scanStructuralBlocksNEON(SB), NOSPLIT, $0-24
	MOVD	input+0(FP), R0
	MOVD	output+8(FP), R1
	MOVD	blocks+16(FP), R2

	MOVD	$·structuralLoTable(SB), R3
	VLD1	(R3), [V28.B16]
	MOVD	$·structuralHiTable(SB), R3
	VLD1	(R3), [V29.B16]
	MOVD	$·lowNibbleMask(SB), R3
	VLD1	(R3), [V30.B16]
	MOVD	$·bitWeights(SB), R3
	VLD1	(R3), [V31.B16]

blocks_loop:
	VLD1.P	16(R0), [V0.B16]
	VLD1.P	16(R0), [V1.B16]
	VLD1.P	16(R0), [V2.B16]
	VLD1.P	16(R0), [V3.B16]

	CLASSIFY(V0, V4, V8)
	CLASSIFY(V1, V5, V9)
	CLASSIFY(V2, V6, V10)
	CLASSIFY(V3, V7, V11)

	VAND	V31.B16, V4.B16, V4.B16
	VAND	V31.B16, V5.B16, V5.B16
	VAND	V31.B16, V6.B16, V6.B16
	VAND	V31.B16, V7.B16, V7.B16

	// Pairwise reductions follow simdjson's ARM64 mask extraction. Operand
	// order keeps the first input chunk in the least-significant mask bits.
	VADDP	V5.B16, V4.B16, V4.B16
	VADDP	V7.B16, V6.B16, V6.B16
	VADDP	V6.B16, V4.B16, V4.B16
	VADDP	V4.B16, V4.B16, V4.B16
	VMOV	V4.D[0], R3
	MOVD.P	R3, 8(R1)

	SUBS	$1, R2
	BNE	blocks_loop
	RET
