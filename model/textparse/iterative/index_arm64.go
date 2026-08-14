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

//go:build arm64

package iterative

import "unsafe"

func scanStructuralBlocks(input []byte, output []uint64) {
	scanStructuralBlocksNEON(unsafe.Pointer(unsafe.SliceData(input)), unsafe.Pointer(unsafe.SliceData(output)), len(output))
}

// scanStructuralBlocksNEON classifies consecutive 64-byte input blocks.
//
//go:noescape
func scanStructuralBlocksNEON(input, output unsafe.Pointer, blocks int)
