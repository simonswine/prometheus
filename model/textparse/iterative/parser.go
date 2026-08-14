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

// Package iterative implements an experimental parser for the Prometheus text
// exposition format using a structural index followed by an iterative grammar
// parser.
package iterative

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/prometheus/common/model"

	"github.com/prometheus/prometheus/model/value"
)

// Kind identifies the kind of an exposition entry.
type Kind uint8

const (
	// Invalid is not a valid entry kind.
	Invalid Kind = iota
	// Series is a sample with a floating-point value.
	Series
	// Help is HELP metadata.
	Help
	// Type is TYPE metadata.
	Type
	// Comment is an ordinary comment.
	Comment
)

// Span is a half-open byte range in the input passed to NewParser.
type Span struct {
	Start int
	End   int
}

// Bytes returns the bytes covered by s.
func (s Span) Bytes(input []byte) []byte {
	return input[s.Start:s.End]
}

// Label contains zero-copy spans for one label.
type Label struct {
	Name         Span
	Value        Span
	NameQuoted   bool
	NameEscaped  bool
	ValueEscaped bool
}

// Entry is the current parsed exposition entry. Labels is reused by the next
// call to Next and must be copied if it needs to be retained.
type Entry struct {
	Kind Kind

	Name        Span
	NameQuoted  bool
	NameEscaped bool

	Labels []Label
	Series Span
	Text   Span

	Value        float64
	Timestamp    int64
	HasTimestamp bool
	MetricType   model.MetricType
}

// Parser parses Prometheus text exposition data.
type Parser struct {
	input  []byte
	index  structuralIndex
	offset int
	labels []Label
}

// NewParser constructs a parser and builds its structural index.
func NewParser(input []byte) *Parser {
	p := &Parser{}
	p.Reset(input)
	return p
}

// Reset prepares p to parse input while retaining its structural index and
// label buffers. Entries returned before Reset must no longer be used.
func (p *Parser) Reset(input []byte) {
	p.input = input
	p.offset = 0
	p.labels = p.labels[:0]
	p.index.reset(input)
}

// Next advances to the next non-empty entry.
func (p *Parser) Next() (Entry, error) {
	for p.offset < len(p.input) {
		lineStart := p.offset
		relativeLineEnd := bytes.IndexByte(p.input[lineStart:], '\n')
		lineEnd := len(p.input)
		if relativeLineEnd < 0 {
			lineEnd = len(p.input)
			p.offset = len(p.input)
		} else {
			lineEnd = lineStart + relativeLineEnd
			p.offset = lineEnd + 1
		}

		start, end := trimSpaceTab(p.input, lineStart, lineEnd)
		if start == end {
			continue
		}
		if p.input[start] == '#' {
			return p.parseComment(start, end)
		}
		return p.parseSample(start, end)
	}
	return Entry{}, io.EOF
}

func (p *Parser) parseComment(start, end int) (Entry, error) {
	pos := skipSpaceTab(p.input, start+1, end)
	keywordEnd := pos
	for keywordEnd < end && !isSpaceTab(p.input[keywordEnd]) {
		keywordEnd++
	}
	keyword := p.input[pos:keywordEnd]
	if string(keyword) != "HELP" && string(keyword) != "TYPE" {
		return Entry{Kind: Comment, Text: Span{Start: start, End: end}}, nil
	}

	pos = skipSpaceTab(p.input, keywordEnd, end)
	if pos == end {
		return Entry{}, p.errorAt(start, end, "expected metric name after %s", keyword)
	}
	name, quoted, escaped, next, err := p.parseName(pos, end, true)
	if err != nil {
		return Entry{}, err
	}
	if next < end && !isSpaceTab(p.input[next]) {
		return Entry{}, p.errorAt(start, end, "expected whitespace after metric name")
	}
	pos = skipSpaceTab(p.input, next, end)

	if string(keyword) == "HELP" {
		text := Span{Start: pos, End: end}
		if !utf8.Valid(text.Bytes(p.input)) {
			return Entry{}, p.errorAt(start, end, "HELP text is not valid UTF-8")
		}
		if err := validateEscapes(text.Bytes(p.input), false); err != nil {
			return Entry{}, p.errorAt(start, end, "invalid HELP text: %v", err)
		}
		return Entry{
			Kind:        Help,
			Name:        name,
			NameQuoted:  quoted,
			NameEscaped: escaped,
			Text:        text,
		}, nil
	}

	typeStart := pos
	for pos < end && !isSpaceTab(p.input[pos]) {
		pos++
	}
	metricType, ok := parseMetricType(p.input[typeStart:pos])
	if !ok {
		return Entry{}, p.errorAt(start, end, "invalid metric type %q", p.input[typeStart:pos])
	}
	if skipSpaceTab(p.input, pos, end) != end {
		return Entry{}, p.errorAt(start, end, "unexpected text after metric type")
	}
	return Entry{
		Kind:        Type,
		Name:        name,
		NameQuoted:  quoted,
		NameEscaped: escaped,
		MetricType:  metricType,
	}, nil
}

func (p *Parser) parseSample(start, end int) (Entry, error) {
	p.labels = p.labels[:0]
	pos := start
	var (
		name       Span
		nameQuoted bool
		nameEscape bool
		err        error
	)

	if p.input[pos] == '{' {
		pos = skipSpaceTab(p.input, pos+1, end)
		if pos == end || p.input[pos] != '"' {
			return Entry{}, p.errorAt(start, end, "expected quoted metric name after opening brace")
		}
		name, nameQuoted, nameEscape, pos, err = p.parseName(pos, end, true)
		if err != nil {
			return Entry{}, err
		}
		pos = skipSpaceTab(p.input, pos, end)
		if pos < end && p.input[pos] == ',' {
			pos, err = p.parseLabels(pos+1, end)
			if err != nil {
				return Entry{}, err
			}
		} else if pos < end && p.input[pos] == '}' {
			pos++
		} else {
			return Entry{}, p.errorAt(start, end, "expected comma or closing brace after metric name")
		}
	} else {
		name, nameQuoted, nameEscape, pos, err = p.parseName(pos, end, false)
		if err != nil {
			return Entry{}, err
		}
		next := skipSpaceTab(p.input, pos, end)
		if next < end && p.input[next] == '{' {
			pos, err = p.parseLabels(next+1, end)
			if err != nil {
				return Entry{}, err
			}
		}
	}

	seriesEnd := pos
	if pos >= end || !isSpaceTab(p.input[pos]) {
		return Entry{}, p.errorAt(start, end, "expected whitespace before sample value")
	}
	pos = skipSpaceTab(p.input, pos, end)
	valueStart := pos
	for pos < end && !isSpaceTab(p.input[pos]) {
		pos++
	}
	if valueStart == pos {
		return Entry{}, p.errorAt(start, end, "expected sample value")
	}
	sampleValue, err := parseFloat(p.input[valueStart:pos])
	if err != nil {
		return Entry{}, p.errorAt(start, end, "invalid sample value: %v", err)
	}
	if math.IsNaN(sampleValue) {
		sampleValue = math.Float64frombits(value.NormalNaN)
	}

	entry := Entry{
		Kind:        Series,
		Name:        name,
		NameQuoted:  nameQuoted,
		NameEscaped: nameEscape,
		Labels:      p.labels,
		Series:      Span{Start: start, End: seriesEnd},
		Value:       sampleValue,
	}
	pos = skipSpaceTab(p.input, pos, end)
	if pos == end {
		return entry, nil
	}
	tsStart := pos
	for pos < end && !isSpaceTab(p.input[pos]) {
		pos++
	}
	entry.Timestamp, err = strconv.ParseInt(string(p.input[tsStart:pos]), 10, 64)
	if err != nil {
		return Entry{}, p.errorAt(start, end, "invalid timestamp: %v", err)
	}
	entry.HasTimestamp = true
	if skipSpaceTab(p.input, pos, end) != end {
		return Entry{}, p.errorAt(start, end, "unexpected text after timestamp")
	}
	return entry, nil
}

func (p *Parser) parseLabels(pos, end int) (int, error) {
	for {
		pos = skipSpaceTab(p.input, pos, end)
		if pos == end {
			return 0, p.errorAt(pos, end, "unterminated label set")
		}
		if p.input[pos] == '}' {
			return pos + 1, nil
		}

		name, quoted, escaped, next, err := p.parseName(pos, end, true)
		if err != nil {
			return 0, err
		}
		if !quoted && !validIdentifier(name.Bytes(p.input), false) {
			return 0, p.errorAt(name.Start, name.End, "invalid label name %q", name.Bytes(p.input))
		}
		pos = skipSpaceTab(p.input, next, end)
		if pos == end || p.input[pos] != '=' {
			return 0, p.errorAt(name.Start, end, "expected equals after label name")
		}
		pos = skipSpaceTab(p.input, pos+1, end)
		if pos == end || p.input[pos] != '"' {
			return 0, p.errorAt(pos, end, "expected quoted label value")
		}
		value, _, valueEscaped, next, err := p.parseName(pos, end, true)
		if err != nil {
			return 0, err
		}
		p.labels = append(p.labels, Label{
			Name:         name,
			Value:        value,
			NameQuoted:   quoted,
			NameEscaped:  escaped,
			ValueEscaped: valueEscaped,
		})
		pos = skipSpaceTab(p.input, next, end)
		if pos == end {
			return 0, p.errorAt(pos, end, "unterminated label set")
		}
		switch p.input[pos] {
		case '}':
			return pos + 1, nil
		case ',':
			pos++
		default:
			return 0, p.errorAt(pos, end, "expected comma or closing brace after label value")
		}
	}
}

func (p *Parser) parseName(pos, end int, allowQuoted bool) (Span, bool, bool, int, error) {
	if allowQuoted && pos < end && p.input[pos] == '"' {
		content, escaped, next, err := p.parseQuoted(pos, end)
		return content, true, escaped, next, err
	}
	start := pos
	for {
		next := nextBit(p.index.structural, pos, end)
		if next < 0 {
			pos = end
			break
		}
		pos = next
		switch p.input[pos] {
		case '\t', ' ', '{', '}', ',', '=':
			goto done
		default:
			pos++
		}
	}
done:
	if start == pos {
		return Span{}, false, false, pos, p.errorAt(start, end, "expected name")
	}
	name := Span{Start: start, End: pos}
	if !validIdentifier(name.Bytes(p.input), true) {
		return Span{}, false, false, pos, p.errorAt(start, pos, "invalid metric name %q", name.Bytes(p.input))
	}
	return name, false, false, pos, nil
}

func (p *Parser) parseQuoted(pos, end int) (Span, bool, int, error) {
	start := pos + 1
	escaped := false
	for pos = start; pos < end; {
		pos = nextBit(p.index.structural, pos, end)
		if pos < 0 {
			break
		}
		switch p.input[pos] {
		case '"':
			content := Span{Start: start, End: pos}
			if !utf8.Valid(content.Bytes(p.input)) {
				return Span{}, false, pos, p.errorAt(start, pos, "quoted string is not valid UTF-8")
			}
			return content, escaped, pos + 1, nil
		case '\\':
			escaped = true
			pos++
			if pos >= end {
				return Span{}, false, pos, p.errorAt(start, end, "unterminated escape sequence")
			}
			switch p.input[pos] {
			case '\\', '"', 'n':
			default:
				return Span{}, false, pos, p.errorAt(start, end, "invalid escape sequence")
			}
		}
		pos++
	}
	return Span{}, false, pos, p.errorAt(start, end, "unterminated quoted string")
}

func (p *Parser) errorAt(start, end int, format string, args ...any) error {
	const maxContext = 80
	if end-start > maxContext {
		end = start + maxContext
	}
	return fmt.Errorf("%s while parsing %q", fmt.Sprintf(format, args...), p.input[start:end])
}

func trimSpaceTab(b []byte, start, end int) (int, int) {
	start = skipSpaceTab(b, start, end)
	for end > start && isSpaceTab(b[end-1]) {
		end--
	}
	return start, end
}

func skipSpaceTab(b []byte, pos, end int) int {
	for pos < end && isSpaceTab(b[pos]) {
		pos++
	}
	return pos
}

func isSpaceTab(b byte) bool {
	return b == ' ' || b == '\t'
}

func validIdentifier(b []byte, metric bool) bool {
	if len(b) == 0 || !identifierStart(b[0], metric) {
		return false
	}
	for _, c := range b[1:] {
		if !identifierStart(c, metric) && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

func identifierStart(b byte, metric bool) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || metric && b == ':'
}

func parseMetricType(b []byte) (model.MetricType, bool) {
	switch string(b) {
	case "counter":
		return model.MetricTypeCounter, true
	case "gauge":
		return model.MetricTypeGauge, true
	case "histogram":
		return model.MetricTypeHistogram, true
	case "summary":
		return model.MetricTypeSummary, true
	case "untyped":
		return model.MetricTypeUnknown, true
	default:
		return model.MetricTypeUnknown, false
	}
}

func parseFloat(b []byte) (float64, error) {
	switch string(b) {
	case "+Inf":
		return math.Inf(1), nil
	case "-Inf":
		return math.Inf(-1), nil
	case "NaN":
		return math.NaN(), nil
	default:
		return strconv.ParseFloat(string(b), 64)
	}
}

func validateEscapes(b []byte, quoted bool) error {
	for i := 0; i < len(b); i++ {
		if b[i] != '\\' {
			continue
		}
		i++
		if i == len(b) {
			return errors.New("unterminated escape sequence")
		}
		if b[i] != '\\' && b[i] != 'n' && (!quoted || b[i] != '"') {
			return fmt.Errorf("unsupported escape sequence \\%c", b[i])
		}
	}
	return nil
}

// Unescape returns an exposition quoted string or HELP text after processing
// its escape sequences. The caller should avoid calling it for unescaped spans.
func Unescape(raw []byte, quoted bool) (string, error) {
	if err := validateEscapes(raw, quoted); err != nil {
		return "", err
	}
	if !strings.ContainsRune(string(raw), '\\') {
		return string(raw), nil
	}
	var builder strings.Builder
	builder.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			builder.WriteByte(raw[i])
			continue
		}
		i++
		switch raw[i] {
		case 'n':
			builder.WriteByte('\n')
		default:
			builder.WriteByte(raw[i])
		}
	}
	return builder.String(), nil
}
