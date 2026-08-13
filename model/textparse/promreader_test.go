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
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"

	"github.com/prometheus/prometheus/model/labels"
)

type promEntrySnapshot struct {
	entry   Entry
	series  string
	hasTS   bool
	ts      int64
	valBits uint64
	labels  labels.Labels
	name    string
	text    string
	mtype   model.MetricType
}

type fixedChunkReader struct {
	data []byte
	size int
}

func (r *fixedChunkReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.data[:min(r.size, len(r.data))])
	r.data = r.data[n:]
	return n, nil
}

type dataErrorReader struct {
	data []byte
	err  error
	done bool
}

func (r *dataErrorReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, r.err
	}
	r.done = true
	return copy(p, r.data), r.err
}

func readPromEntries(p Parser) ([]promEntrySnapshot, error) {
	var entries []promEntrySnapshot
	for {
		entry, err := p.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return entries, nil
			}
			return entries, err
		}

		snapshot := promEntrySnapshot{entry: entry}
		switch entry {
		case EntrySeries:
			series, ts, value := p.Series()
			snapshot.series = string(series)
			snapshot.valBits = math.Float64bits(value)
			if ts != nil {
				snapshot.hasTS = true
				snapshot.ts = *ts
			}
			p.Labels(&snapshot.labels)
		case EntryHelp:
			name, text := p.Help()
			snapshot.name, snapshot.text = string(name), string(text)
		case EntryType:
			name, mtype := p.Type()
			snapshot.name, snapshot.mtype = string(name), mtype
		case EntryComment:
			snapshot.text = string(p.Comment())
		}
		entries = append(entries, snapshot)
	}
}

func TestPromReaderParserMatchesPromParser(t *testing.T) {
	bodies := []string{
		"",
		"\n\n",
		"a 1\nb 2 123\n",
		"a{x=\"y\",braces=\"{}\"} 1\n",
		"a{x=\"escaped \\\" quote and \\\\ slash\"} 1\n",
		"a{x=\"line one\nline two\"} 1\nb 2\n",
		"{\"metric.name\",x=\"y\"} 1\n",
		"# ordinary comment with \"quotes and {braces}\n#\n",
		"# HELP a Some \\n help.\n# TYPE a counter\na 1\n",
		"# HELP \"metric\nname\" Some help.\na 1\n",
		"  \n\ta 1\n",
		"a 1\nb 2",
	}

	for bodyNumber, body := range bodies {
		t.Run(strconv.Itoa(bodyNumber), func(t *testing.T) {
			want, wantErr := readPromEntries(NewPromParser([]byte(body), labels.NewSymbolTable(), false))
			for chunkSize := 1; chunkSize <= max(1, len(body)); chunkSize++ {
				t.Run("chunk="+strconv.Itoa(chunkSize), func(t *testing.T) {
					reader := &fixedChunkReader{data: []byte(body), size: chunkSize}
					got, gotErr := readPromEntries(newPromReaderParser(reader, labels.NewSymbolTable(), false))
					require.Equal(t, errorText(wantErr), errorText(gotErr))
					require.Equal(t, want, got)
				})
			}
		})
	}
}

func TestPromReaderParserReportsReaderError(t *testing.T) {
	wantErr := errors.New("read failed")
	p := newPromReaderParser(&dataErrorReader{data: []byte("a 1\n"), err: wantErr}, labels.NewSymbolTable(), false)

	entry, err := p.Next()
	require.NoError(t, err)
	require.Equal(t, EntrySeries, entry)

	_, err = p.Next()
	require.ErrorIs(t, err, wantErr)
}

func TestPromReaderParserAccessorLifetime(t *testing.T) {
	p := newPromReaderParser(strings.NewReader("a{x=\"y\"} 1\nb 2\n"), labels.NewSymbolTable(), false)

	entry, err := p.Next()
	require.NoError(t, err)
	require.Equal(t, EntrySeries, entry)
	series, _, _ := p.Series()
	require.Equal(t, "a{x=\"y\"}", string(series))

	entry, err = p.Next()
	require.NoError(t, err)
	require.Equal(t, EntrySeries, entry)
	require.Equal(t, "b", string(func() []byte { b, _, _ := p.Series(); return b }()))
}

func TestPromReaderParserStagedSeries(t *testing.T) {
	p := newPromReaderParser(strings.NewReader("a{x=\"}\",escaped=\"\\\"}\"} 1 123\nb 2\n"), labels.NewSymbolTable(), false)

	entry, err := p.NextSeries()
	require.NoError(t, err)
	require.Equal(t, EntrySeries, entry)
	require.Equal(t, `a{x="}",escaped="\"}"}`, string(p.SeriesKey()))

	var got labels.Labels
	builder := labels.NewScratchBuilderWithSymbolTable(labels.NewSymbolTable(), 16)
	require.NoError(t, p.ParseLabels(&builder))
	got = builder.Labels()
	require.Equal(t, labels.FromStrings("__name__", "a", "escaped", `"}`, "x", "}"), got)
	ts, value, err := p.ParseSeries()
	require.NoError(t, err)
	require.Equal(t, 1.0, value)
	require.NotNil(t, ts)
	require.Equal(t, int64(123), *ts)

	entry, err = p.NextSeries()
	require.NoError(t, err)
	require.Equal(t, EntrySeries, entry)
	require.Equal(t, "b", string(p.SeriesKey()))
	ts, value, err = p.ParseSeries()
	require.NoError(t, err)
	require.Nil(t, ts)
	require.Equal(t, 2.0, value)
}

func TestPromReaderParserSeriesKeyBoundaries(t *testing.T) {
	for _, tc := range []struct {
		record string
		key    string
	}{
		{record: "metric 1\n", key: "metric"},
		{record: "\tmetric 1\n", key: "\tmetric"},
		{record: "metric{} 1\n", key: "metric{}"},
		{record: "metric{x=\"}\"} 1\n", key: "metric{x=\"}\"}"},
		{record: "metric{x=\"\\\"}\"} 1\n", key: "metric{x=\"\\\"}\"}"},
		{record: "{\"metric.name\",x=\"y\"} 1\n", key: "{\"metric.name\",x=\"y\"}"},
		{record: "metric {x=\"y\"}\n", key: "metric"},
	} {
		t.Run(tc.record, func(t *testing.T) {
			p := newPromReaderParser(&fixedChunkReader{data: []byte(tc.record), size: 1}, labels.NewSymbolTable(), false)
			entry, err := p.NextSeries()
			require.NoError(t, err)
			require.Equal(t, EntrySeries, entry)
			require.Equal(t, tc.key, string(p.SeriesKey()))
		})
	}
}

func TestPromReaderParserIncompleteLabeledSeriesKey(t *testing.T) {
	for _, record := range []string{
		"metric{x=\"y\" 1\n",
		"metric{x=\"y\" 1",
		"{\"metric.name\",x=\"y\" 1\n",
	} {
		t.Run(record, func(t *testing.T) {
			p := newPromReaderParser(&fixedChunkReader{data: []byte(record), size: 1}, labels.NewSymbolTable(), false)
			_, err := p.NextSeries()
			require.ErrorContains(t, err, "incomplete labeled series key")
		})
	}
}

// TestPromReaderParserSuffixIsNotQuoteTracked pins that quotes and braces after
// the series key are ordinary bytes: the record still ends at the next line
// ending, so a skipped malformed suffix does not swallow the record after it.
func TestPromReaderParserSuffixIsNotQuoteTracked(t *testing.T) {
	for _, body := range []string{
		"a 1 \" {\nb 2\n",
		"a{x=\"y\"} 1 }\"{\nb 2\n",
	} {
		t.Run(body, func(t *testing.T) {
			for chunkSize := 1; chunkSize <= len(body); chunkSize++ {
				p := newPromReaderParser(&fixedChunkReader{data: []byte(body), size: chunkSize}, labels.NewSymbolTable(), false)

				entry, err := p.NextSeries()
				require.NoError(t, err)
				require.Equal(t, EntrySeries, entry)
				require.NoError(t, p.SkipSeries())

				entry, err = p.NextSeries()
				require.NoError(t, err)
				require.Equal(t, EntrySeries, entry)
				require.Equal(t, "b", string(p.SeriesKey()))
				_, value, err := p.ParseSeries()
				require.NoError(t, err)
				require.Equal(t, 2.0, value)

				_, err = p.NextSeries()
				require.ErrorIs(t, err, io.EOF)
			}
		})
	}
}

func TestPromReaderParserQuoteOffsetsMatchEagerLabels(t *testing.T) {
	for _, record := range []string{
		`metric{plain="value","quoted"="escaped \" value",} 1` + "\n",
		`{"metric.name","quoted.label"="value",plain="other"} 1` + "\n",
		`metric{first="one" second="two"} 1` + "\n",
	} {
		t.Run(record, func(t *testing.T) {
			want, wantErr := readPromEntries(NewPromParser([]byte(record), labels.NewSymbolTable(), false))
			require.NoError(t, wantErr)

			p := newPromReaderParser(&fixedChunkReader{data: []byte(record), size: 1}, labels.NewSymbolTable(), false)
			got, gotErr := readPromEntries(p)
			require.NoError(t, gotErr)
			require.Equal(t, want, got)
		})
	}
}

func TestPromReaderParserMalformedKeyFallsBackToEagerError(t *testing.T) {
	for _, record := range []string{
		`metric{=""} 1` + "\n",
		`metric{label=unquoted} 1` + "\n",
		`metric{"name",other="value"} 1` + "\n",
	} {
		t.Run(record, func(t *testing.T) {
			_, wantErr := readPromEntries(NewPromParser([]byte(record), labels.NewSymbolTable(), false))
			require.Error(t, wantErr)

			_, gotErr := readPromEntries(newPromReaderParser(strings.NewReader(record), labels.NewSymbolTable(), false))
			require.Equal(t, errorText(wantErr), errorText(gotErr))
		})
	}
}

func TestPromReaderParserSkipSeries(t *testing.T) {
	p := newPromReaderParser(strings.NewReader("a not-a-value\nb 2\n"), labels.NewSymbolTable(), false)

	entry, err := p.NextSeries()
	require.NoError(t, err)
	require.Equal(t, EntrySeries, entry)
	require.Equal(t, "a", string(p.SeriesKey()))
	require.NoError(t, p.SkipSeries())

	entry, err = p.NextSeries()
	require.NoError(t, err)
	require.Equal(t, EntrySeries, entry)
	require.Equal(t, "b", string(p.SeriesKey()))
}

func TestPromReaderParserRejectsUnresolvedSeries(t *testing.T) {
	p := newPromReaderParser(strings.NewReader("a 1\nb 2\n"), labels.NewSymbolTable(), false)

	_, err := p.NextSeries()
	require.NoError(t, err)
	_, err = p.NextSeries()
	require.ErrorIs(t, err, errPromSeriesUnresolved)
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
