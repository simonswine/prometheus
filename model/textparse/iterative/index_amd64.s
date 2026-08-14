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

#define CLASSIFY(input, low, high) \
	VPAND	Y14, input, low \
	VPSRLW	$4, input, high \
	VPAND	Y14, high, high \
	VPSHUFB low, Y12, low \
	VPSHUFB high, Y13, high \
	VPAND	high, low, low \
	VPCMPEQB Y15, low, low

// Each 128-bit lane needs its own copy because VPSHUFB does not cross lanes.
DATA ·structuralLoTableAVX2+0(SB)/8, $0x0000000002020002
DATA ·structuralLoTableAVX2+8(SB)/8, $0x0000140a10010100
DATA ·structuralLoTableAVX2+16(SB)/8, $0x0000000002020002
DATA ·structuralLoTableAVX2+24(SB)/8, $0x0000140a10010100
GLOBL ·structuralLoTableAVX2(SB), RODATA|NOPTR, $32

DATA ·structuralHiTableAVX2+0(SB)/8, $0x1000080004020001
DATA ·structuralHiTableAVX2+8(SB)/8, $0x0000000000000000
DATA ·structuralHiTableAVX2+16(SB)/8, $0x1000080004020001
DATA ·structuralHiTableAVX2+24(SB)/8, $0x0000000000000000
GLOBL ·structuralHiTableAVX2(SB), RODATA|NOPTR, $32

DATA ·lowNibbleMaskAVX2+0(SB)/8, $0x0f0f0f0f0f0f0f0f
DATA ·lowNibbleMaskAVX2+8(SB)/8, $0x0f0f0f0f0f0f0f0f
DATA ·lowNibbleMaskAVX2+16(SB)/8, $0x0f0f0f0f0f0f0f0f
DATA ·lowNibbleMaskAVX2+24(SB)/8, $0x0f0f0f0f0f0f0f0f
GLOBL ·lowNibbleMaskAVX2(SB), RODATA|NOPTR, $32

// func scanStructuralBlocksAVX2(input, output unsafe.Pointer, blocks int)
TEXT ·scanStructuralBlocksAVX2(SB), NOSPLIT, $0-24
	MOVQ	input+0(FP), SI
	MOVQ	output+8(FP), DI
	MOVQ	blocks+16(FP), CX

	VMOVDQU	·structuralLoTableAVX2(SB), Y12
	VMOVDQU	·structuralHiTableAVX2(SB), Y13
	VMOVDQU	·lowNibbleMaskAVX2(SB), Y14
	VPXOR	Y15, Y15, Y15

blocks_loop:
	VMOVDQU	(SI), Y0
	VMOVDQU	32(SI), Y3

	CLASSIFY(Y0, Y1, Y2)
	CLASSIFY(Y3, Y4, Y5)

	// VPCMPEQB marked non-matches, so invert both extracted masks.
	VPMOVMSKB	Y1, AX
	VPMOVMSKB	Y4, DX
	NOTL	AX
	NOTL	DX
	SHLQ	$32, DX
	ORQ	DX, AX
	MOVQ	AX, (DI)

	ADDQ	$64, SI
	ADDQ	$8, DI
	DECQ	CX
	JNZ	blocks_loop

	VZEROUPPER
	RET
