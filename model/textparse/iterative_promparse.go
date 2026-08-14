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

	"github.com/prometheus/common/model"

	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/textparse/iterative"
	"github.com/prometheus/prometheus/schema"
)

// IterativePromParser adapts the iterative Prometheus text parser to the
// Parser interface.
type IterativePromParser struct {
	parser *iterative.Parser
	input  []byte
	entry  iterative.Entry

	builder                 labels.ScratchBuilder
	metricType              model.MetricType
	enableTypeAndUnitLabels bool
	textScratch             []byte
}

// NewIterativePromParser returns a parser for Prometheus text exposition.
// Callers may reuse the returned parser with Reset.
func NewIterativePromParser(b []byte, st *labels.SymbolTable, enableTypeAndUnitLabels bool) *IterativePromParser {
	if st == nil {
		st = labels.NewSymbolTable()
	}
	p := &IterativePromParser{
		parser:                  iterative.NewParser(b),
		input:                   b,
		builder:                 labels.NewScratchBuilderWithSymbolTable(st, 16),
		metricType:              model.MetricTypeUnknown,
		enableTypeAndUnitLabels: enableTypeAndUnitLabels,
	}
	return p
}

// Reset prepares p to parse b while retaining its structural index, label,
// and unescaping buffer.
func (p *IterativePromParser) Reset(b []byte) {
	p.input = b
	p.entry = iterative.Entry{}
	p.metricType = model.MetricTypeUnknown
	p.parser.Reset(b)
}

// Series returns the bytes of the current series, its optional timestamp, and
// its value.
func (p *IterativePromParser) Series() ([]byte, *int64, float64) {
	if p.entry.HasTimestamp {
		return p.entry.Series.Bytes(p.input), &p.entry.Timestamp, p.entry.Value
	}
	return p.entry.Series.Bytes(p.input), nil, p.entry.Value
}

// Histogram returns no histogram because Prometheus text does not support
// sparse histograms.
func (*IterativePromParser) Histogram() ([]byte, *int64, *histogram.Histogram, *histogram.FloatHistogram) {
	return nil, nil, nil, nil
}

// Help returns the metric name and help text of the current entry.
func (p *IterativePromParser) Help() ([]byte, []byte) {
	return p.entry.Name.Bytes(p.input),
		p.unescapedBytes(p.entry.Text, hasEscape(p.entry.Text.Bytes(p.input)), false, &p.textScratch)
}

// Type returns the metric name and type of the current entry.
func (p *IterativePromParser) Type() ([]byte, model.MetricType) {
	return p.entry.Name.Bytes(p.input), p.entry.MetricType
}

// Unit returns no unit because Prometheus text has no UNIT metadata.
func (*IterativePromParser) Unit() ([]byte, []byte) {
	return nil, nil
}

// Comment returns the current comment.
func (p *IterativePromParser) Comment() []byte {
	return p.entry.Text.Bytes(p.input)
}

// Labels writes the labels of the current sample into l.
func (p *IterativePromParser) Labels(l *labels.Labels) {
	p.builder.Reset()
	metricName := p.unescapedString(p.entry.Name, p.entry.NameEscaped, true)
	metadata := schema.Metadata{Name: metricName, Type: p.metricType}
	if p.enableTypeAndUnitLabels {
		metadata.AddToLabels(&p.builder)
	} else {
		p.builder.Add(labels.MetricName, metricName)
	}

	for _, label := range p.entry.Labels {
		name := p.unescapedString(label.Name, label.NameEscaped, true)
		if p.enableTypeAndUnitLabels && !metadata.IsEmptyFor(name) {
			continue
		}
		value := p.unescapedString(label.Value, label.ValueEscaped, true)
		p.builder.Add(name, normalizeFloatsInLabelValues(p.metricType, name, value))
	}
	p.builder.Sort()
	*l = p.builder.Labels()
}

// Exemplar returns false because Prometheus text does not support exemplars.
func (*IterativePromParser) Exemplar(*exemplar.Exemplar) bool {
	return false
}

// StartTimestamp returns zero because start timestamps are not supported.
func (*IterativePromParser) StartTimestamp() int64 {
	return 0
}

// Next advances to the next entry.
func (p *IterativePromParser) Next() (Entry, error) {
	entry, err := p.parser.Next()
	if err != nil {
		if err == io.EOF {
			return EntryInvalid, io.EOF
		}
		return EntryInvalid, err
	}
	p.entry = entry
	switch entry.Kind {
	case iterative.Help:
		return EntryHelp, nil
	case iterative.Type:
		p.metricType = entry.MetricType
		return EntryType, nil
	case iterative.Series:
		return EntrySeries, nil
	case iterative.Comment:
		return EntryComment, nil
	default:
		return EntryInvalid, nil
	}
}

func (p *IterativePromParser) unescapedString(span iterative.Span, escaped, quoted bool) string {
	raw := span.Bytes(p.input)
	if !escaped {
		return yoloString(raw)
	}
	value, err := iterative.Unescape(raw, quoted)
	if err != nil {
		panic("iterative parser returned an invalid escape sequence: " + err.Error())
	}
	return value
}

func (p *IterativePromParser) unescapedBytes(span iterative.Span, escaped, quoted bool, scratch *[]byte) []byte {
	raw := span.Bytes(p.input)
	if !escaped {
		return raw
	}
	value, err := iterative.Unescape(raw, quoted)
	if err != nil {
		panic("iterative parser returned an invalid escape sequence: " + err.Error())
	}
	*scratch = append((*scratch)[:0], value...)
	return *scratch
}

func hasEscape(b []byte) bool {
	for _, c := range b {
		if c == '\\' {
			return true
		}
	}
	return false
}

var _ Parser = (*IterativePromParser)(nil)
