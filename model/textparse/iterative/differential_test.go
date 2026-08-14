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

package iterative_test

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/textparse"
	"github.com/prometheus/prometheus/model/textparse/iterative"
)

func TestMatchesPromParser(t *testing.T) {
	input := []byte(`# HELP requests_total Total requests.
# TYPE requests_total counter
# a comment
requests_total{method="get",code="200"} 12 1234
temperature_celsius 21.5
{"my.metric","quoted.label"="value"} -1
`)
	want := textparse.NewPromParser(input, labels.NewSymbolTable(), false)
	got := iterative.NewParser(input)

	for {
		wantKind, wantErr := want.Next()
		gotEntry, gotErr := got.Next()
		require.Equal(t, wantErr == io.EOF, gotErr == io.EOF)
		if wantErr == io.EOF {
			break
		}
		require.NoError(t, wantErr)
		require.NoError(t, gotErr)

		switch wantKind {
		case textparse.EntryHelp:
			require.Equal(t, iterative.Help, gotEntry.Kind)
			wantName, wantHelp := want.Help()
			require.Equal(t, string(wantName), string(gotEntry.Name.Bytes(input)))
			gotHelp, err := iterative.Unescape(gotEntry.Text.Bytes(input), false)
			require.NoError(t, err)
			require.Equal(t, string(wantHelp), gotHelp)
		case textparse.EntryType:
			require.Equal(t, iterative.Type, gotEntry.Kind)
			wantName, wantType := want.Type()
			require.Equal(t, string(wantName), string(gotEntry.Name.Bytes(input)))
			require.Equal(t, wantType, gotEntry.MetricType)
		case textparse.EntryComment:
			require.Equal(t, iterative.Comment, gotEntry.Kind)
			require.Equal(t, string(want.Comment()), string(gotEntry.Text.Bytes(input)))
		case textparse.EntrySeries:
			require.Equal(t, iterative.Series, gotEntry.Kind)
			wantSeries, wantTimestamp, wantValue := want.Series()
			require.Equal(t, string(wantSeries), string(gotEntry.Series.Bytes(input)))
			require.Equal(t, wantValue, gotEntry.Value)
			require.Equal(t, wantTimestamp != nil, gotEntry.HasTimestamp)
			if wantTimestamp != nil {
				require.Equal(t, *wantTimestamp, gotEntry.Timestamp)
			}
		default:
			t.Fatalf("unexpected entry kind %v", wantKind)
		}
	}
}

func BenchmarkParser(b *testing.B) {
	var input strings.Builder
	input.Grow(128 * 1000)
	for i := range 1000 {
		fmt.Fprintf(&input, "http_requests_total{method=\"get\",code=\"200\",instance=\"host-%d\"} %d %d\n", i%32, i, 1700000000000+i)
	}
	data := []byte(input.String())

	b.Run("iterative", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		p := iterative.NewParser(data)
		b.ResetTimer()
		for range b.N {
			p.Reset(data)
			for {
				_, err := p.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		}
	})

	b.Run("PromParser", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		for range b.N {
			p := textparse.NewPromParser(data, labels.NewSymbolTable(), false)
			for {
				_, err := p.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		}
	})
}
