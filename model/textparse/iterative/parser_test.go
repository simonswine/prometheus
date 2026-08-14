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
	"io"
	"math"
	"math/rand"
	"testing"

	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
)

func TestStructuralIndex(t *testing.T) {
	input := make([]byte, 4096)
	rng := rand.New(rand.NewSource(0))
	_, err := rng.Read(input)
	require.NoError(t, err)

	// Ensure every possible byte occurs independently of the random input.
	for i := range 256 {
		input[i] = byte(i)
	}

	var idx structuralIndex
	idx.reset(input)
	for pos, b := range input {
		gotStructural := idx.structural[pos/64]&(uint64(1)<<(pos%64)) != 0
		require.Equalf(t, isStructural(b), gotStructural, "structural byte at offset %d", pos)
	}
}

func TestParser(t *testing.T) {
	input := []byte(`# HELP http_requests_total The total number of HTTP requests.
# TYPE http_requests_total counter
# ordinary comment
http_requests_total{method="post",code="200",} 1027 1395066363000
msdos_file_access_time_seconds{path="C:\\DIR\\FILE.TXT",error="Cannot find file:\n\"FILE.TXT\""} 1.458255915e9
{"my.dotted.metric", "error.message"="Not Found"} 1
something_weird{problem="division by zero"} +Inf -3982045
`)
	p := NewParser(input)

	entry, err := p.Next()
	require.NoError(t, err)
	require.Equal(t, Help, entry.Kind)
	require.Equal(t, "http_requests_total", string(entry.Name.Bytes(input)))
	require.Equal(t, "The total number of HTTP requests.", string(entry.Text.Bytes(input)))

	entry, err = p.Next()
	require.NoError(t, err)
	require.Equal(t, Type, entry.Kind)
	require.Equal(t, model.MetricTypeCounter, entry.MetricType)

	entry, err = p.Next()
	require.NoError(t, err)
	require.Equal(t, Comment, entry.Kind)
	require.Equal(t, "# ordinary comment", string(entry.Text.Bytes(input)))

	entry, err = p.Next()
	require.NoError(t, err)
	require.Equal(t, Series, entry.Kind)
	require.Equal(t, float64(1027), entry.Value)
	require.True(t, entry.HasTimestamp)
	require.Equal(t, int64(1395066363000), entry.Timestamp)
	require.Len(t, entry.Labels, 2)
	require.Equal(t, "method", string(entry.Labels[0].Name.Bytes(input)))
	require.Equal(t, "post", string(entry.Labels[0].Value.Bytes(input)))

	entry, err = p.Next()
	require.NoError(t, err)
	require.Len(t, entry.Labels, 2)
	path, err := Unescape(entry.Labels[0].Value.Bytes(input), true)
	require.NoError(t, err)
	require.Equal(t, `C:\DIR\FILE.TXT`, path)
	message, err := Unescape(entry.Labels[1].Value.Bytes(input), true)
	require.NoError(t, err)
	require.Equal(t, "Cannot find file:\n\"FILE.TXT\"", message)

	entry, err = p.Next()
	require.NoError(t, err)
	require.True(t, entry.NameQuoted)
	name, err := Unescape(entry.Name.Bytes(input), true)
	require.NoError(t, err)
	require.Equal(t, "my.dotted.metric", name)
	require.Len(t, entry.Labels, 1)
	require.True(t, entry.Labels[0].NameQuoted)

	entry, err = p.Next()
	require.NoError(t, err)
	require.True(t, math.IsInf(entry.Value, 1))
	require.Equal(t, int64(-3982045), entry.Timestamp)

	_, err = p.Next()
	require.ErrorIs(t, err, io.EOF)
}

func TestParserQuotedMetadata(t *testing.T) {
	input := []byte("# HELP \"my.metric\" Escaped \\\\ and newline\\n.\n# TYPE \"my.metric\" gauge\n")
	p := NewParser(input)

	entry, err := p.Next()
	require.NoError(t, err)
	require.True(t, entry.NameQuoted)
	help, err := Unescape(entry.Text.Bytes(input), false)
	require.NoError(t, err)
	require.Equal(t, "Escaped \\ and newline\n.", help)

	entry, err = p.Next()
	require.NoError(t, err)
	require.Equal(t, model.MetricTypeGauge, entry.MetricType)
}

func TestParserErrors(t *testing.T) {
	tests := map[string]string{
		"invalid metric name":        "a.b 1\n",
		"missing value":              "metric\n",
		"invalid value":              "metric nope\n",
		"invalid timestamp":          "metric 1 nope\n",
		"unterminated labels":        "metric{label=\"value\" 1\n",
		"unquoted label value":       "metric{label=value} 1\n",
		"invalid quoted escape":      "metric{label=\"\\t\"} 1\n",
		"missing quoted metric name": "{label=\"value\"} 1\n",
		"invalid type":               "# TYPE metric info\n",
		"extra type text":            "# TYPE metric gauge extra\n",
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := NewParser([]byte(input)).Next()
			require.Error(t, err)
		})
	}
}

func TestParserResetReusesBuffers(t *testing.T) {
	input := []byte("metric{label=\"value\"} 1 2\n")
	p := NewParser(input)

	for range 2 {
		p.Reset(input)
		entry, err := p.Next()
		require.NoError(t, err)
		require.Equal(t, float64(1), entry.Value)
		require.Equal(t, int64(2), entry.Timestamp)
		_, err = p.Next()
		require.ErrorIs(t, err, io.EOF)
	}

	allocs := testing.AllocsPerRun(100, func() {
		p.Reset(input)
		_, err := p.Next()
		require.NoError(t, err)
	})
	require.Zero(t, allocs)
}
