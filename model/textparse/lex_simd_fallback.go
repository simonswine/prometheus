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

//go:build !goexperiment.simd || !amd64

package textparse

func scanMetricNameFast(_ []byte, start int) int {
	return start
}

func scanLabelNameFast(_ []byte, start int) int {
	return start
}

func scanPromValueFast(_ []byte, start int) int {
	return start
}

func scanPromTimestampFast(_ []byte, start int) int {
	return start
}

func scanUnescapedQuotedFast(_ []byte, start int, _ bool) int {
	return start
}

func scanNewlineFast(_ []byte, _ int) int {
	return -1
}
