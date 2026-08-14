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
	"io"
	"math"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/prometheus/prometheus/model/labels"
)

func TestIterativePromParserMatchesPromParserTestdata(t *testing.T) {
	for _, name := range []string{
		"testdata/alltypes.237mfs.nometa.prom.txt",
		"testdata/alltypes.237mfs.prom.txt",
	} {
		t.Run(name, func(t *testing.T) {
			input, err := os.ReadFile(name)
			require.NoError(t, err)
			compareParsers(
				t,
				NewPromParser(input, labels.NewSymbolTable(), false),
				NewIterativePromParser(input, labels.NewSymbolTable(), false),
			)
		})
	}
}

func TestIterativePromParserMatchesPromParser(t *testing.T) {
	input := []byte(`# HELP requests_total Total requests.\nSecond line.
# TYPE requests_total counter
# ordinary comment
requests_total{method="get",code="200",path="C:\\tmp"} 12 1234
temperature_celsius 21.5
{"my.metric","quoted.label"="value"} -1
# HELP "my\\metric" Escaped metric name.
`)

	for _, enableTypeAndUnitLabels := range []bool{false, true} {
		t.Run(typeAndUnitLabelsTestName(enableTypeAndUnitLabels), func(t *testing.T) {
			want := NewPromParser(input, labels.NewSymbolTable(), enableTypeAndUnitLabels)
			got := NewIterativePromParser(input, labels.NewSymbolTable(), enableTypeAndUnitLabels)
			compareParsers(t, want, got)
		})
	}
}

func TestIterativePromParserReset(t *testing.T) {
	input := []byte("metric{label=\"value\"} 1 2\n")
	p := NewIterativePromParser(input, labels.NewSymbolTable(), false)

	for range 2 {
		p.Reset(input)
		entry, err := p.Next()
		require.NoError(t, err)
		require.Equal(t, EntrySeries, entry)
		series, timestamp, value := p.Series()
		require.Equal(t, "metric{label=\"value\"}", string(series))
		require.Equal(t, int64(2), *timestamp)
		require.Equal(t, float64(1), value)
		_, err = p.Next()
		require.ErrorIs(t, err, io.EOF)
	}
}

func BenchmarkIterativePromParserAdapter(b *testing.B) {
	input, err := os.ReadFile("testdata/alltypes.237mfs.prom.txt")
	require.NoError(b, err)

	run := func(b *testing.B, newParser func() Parser) {
		b.Helper()
		b.ReportAllocs()
		b.SetBytes(int64(len(input)))
		var lset labels.Labels
		for b.Loop() {
			p := newParser()
			for {
				entry, err := p.Next()
				if err == io.EOF {
					break
				}
				require.NoError(b, err)
				if entry == EntrySeries {
					p.Labels(&lset)
				}
			}
		}
	}

	b.Run("iterative/new", func(b *testing.B) {
		st := labels.NewSymbolTable()
		run(b, func() Parser {
			return NewIterativePromParser(input, st, false)
		})
	})
	b.Run("iterative/reset", func(b *testing.B) {
		p := NewIterativePromParser(input, labels.NewSymbolTable(), false)
		run(b, func() Parser {
			p.Reset(input)
			return p
		})
	})
	b.Run("PromParser/new", func(b *testing.B) {
		st := labels.NewSymbolTable()
		run(b, func() Parser {
			return NewPromParser(input, st, false)
		})
	})
}

func compareParsers(t *testing.T, want, got Parser) {
	t.Helper()
	for {
		wantEntry, wantErr := want.Next()
		gotEntry, gotErr := got.Next()
		require.Equal(t, wantErr == io.EOF, gotErr == io.EOF)
		if wantErr == io.EOF {
			return
		}
		require.NoError(t, wantErr)
		require.NoError(t, gotErr)
		require.Equal(t, wantEntry, gotEntry)

		switch wantEntry {
		case EntryHelp:
			wantName, wantText := want.Help()
			gotName, gotText := got.Help()
			require.Equal(t, string(wantName), string(gotName))
			require.Equal(t, string(wantText), string(gotText))
		case EntryType:
			wantName, wantType := want.Type()
			gotName, gotType := got.Type()
			require.Equal(t, string(wantName), string(gotName))
			require.Equal(t, wantType, gotType)
		case EntryComment:
			require.Equal(t, string(want.Comment()), string(got.Comment()))
		case EntrySeries:
			wantSeries, wantTimestamp, wantValue := want.Series()
			gotSeries, gotTimestamp, gotValue := got.Series()
			require.Equal(t, string(wantSeries), string(gotSeries))
			require.Equal(t, wantTimestamp, gotTimestamp)
			if math.IsNaN(wantValue) {
				require.True(t, math.IsNaN(gotValue))
				require.Equal(t, math.Float64bits(wantValue), math.Float64bits(gotValue))
			} else {
				require.Equal(t, wantValue, gotValue)
			}

			var wantLabels, gotLabels labels.Labels
			want.Labels(&wantLabels)
			got.Labels(&gotLabels)
			require.Equal(t, wantLabels, gotLabels, "series %q", gotSeries)
		}
	}
}

func typeAndUnitLabelsTestName(enabled bool) string {
	if enabled {
		return "type-and-unit-labels"
	}
	return "ordinary-labels"
}
