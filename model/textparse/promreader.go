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
	"bytes"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/prometheus/common/model"

	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/textparse/bytereader"
)

// promReaderParser reads one complete Prometheus text record at a time and
// delegates its validation and decoding to PromParser.
type promReaderParser struct {
	r        *bytereader.Reader
	eager    *PromParser
	scan     promRecordScan
	pending  int
	scratch  []byte
	keyBuf   []byte
	quotes   []int
	quoteBuf [8]int
	record   []byte
	keyEnd   int
	state    promReaderState
}

// promScanPhase is the part of a record the scanner is currently in. Only the
// label section needs per-byte quote and escape tracking; everything else is
// bounded by a single delimiter search.
type promScanPhase uint8

const (
	promScanStart promScanPhase = iota
	promScanName
	promScanLabels
	promScanSuffix
	promScanComment
	promScanMetadata
)

// promRecordScan is the resumable state of one record scan. A record may span
// several reads, so the scan continues where the previous window ended instead
// of starting over.
type promRecordScan struct {
	phase   promScanPhase
	mode    promRecordMode
	pos     int
	keyEnd  int
	inQuote bool
	escaped bool
}

type promReaderState uint8

const (
	promReaderReady promReaderState = iota
	promReaderKey
	promReaderLabels
	promReaderResolved
)

var (
	errPromSeriesUnresolved = errors.New("cannot advance past unresolved series")
	errNoPromSeries         = errors.New("no current unresolved series")

	_ Parser       = (*promReaderParser)(nil)
	_ StagedParser = (*promReaderParser)(nil)
)

func newPromReaderParser(r io.Reader, st *labels.SymbolTable, enableTypeAndUnitLabels bool) *promReaderParser {
	if st == nil {
		st = labels.NewSymbolTable()
	}
	p := &promReaderParser{
		r: bytereader.New(r, 0),
		eager: &PromParser{
			l:                       &promlexer{},
			builder:                 labels.NewScratchBuilderWithSymbolTable(st, 16),
			enableTypeAndUnitLabels: enableTypeAndUnitLabels,
		},
	}
	p.quotes = p.quoteBuf[:0]
	return p
}

// Reset prepares the parser to read a new scrape while retaining its buffers.
func (p *promReaderParser) Reset(r io.Reader) {
	p.r.Reset(r)
	p.scan = promRecordScan{}
	p.pending = 0
	p.scratch = p.scratch[:0]
	p.keyBuf = p.keyBuf[:0]
	p.quotes = p.quoteBuf[:0]
	p.record = nil
	p.keyEnd = 0
	p.state = promReaderReady

	p.eager.series = nil
	p.eager.text = nil
	p.eager.mtype = model.MetricTypeUnknown
	p.eager.val = 0
	p.eager.ts = 0
	p.eager.hasTS = false
	p.eager.start = 0
	p.eager.offsets = p.eager.offsets[:0]
	p.eager.builder.Reset()
	*p.eager.l = promlexer{}
}

// Next advances to and eagerly parses the next complete record.
func (p *promReaderParser) Next() (Entry, error) {
	entry, err := p.NextSeries()
	if err != nil || entry != EntrySeries {
		return entry, err
	}
	if err := p.parseKey(); err != nil {
		return EntryInvalid, err
	}
	if _, _, err := p.ParseSeries(); err != nil {
		return EntryInvalid, err
	}
	return EntrySeries, nil
}

// NextSeries advances to the next entry. Series entries stop after their raw
// key has been bounded; metadata and comments are parsed eagerly.
func (p *promReaderParser) NextSeries() (Entry, error) {
	if p.state == promReaderKey || p.state == promReaderLabels {
		return EntryInvalid, errPromSeriesUnresolved
	}
	if p.pending > 0 {
		p.r.Release(p.pending)
		p.pending = 0
	}
	p.record = nil
	p.keyEnd = 0
	p.state = promReaderReady

	for {
		record, n, keyEnd, mode, final, err := p.nextRecord()
		if err != nil {
			return EntryInvalid, err
		}
		if n == 0 {
			return EntryInvalid, io.EOF
		}
		if mode == promRecordBlank {
			p.r.Release(n)
			continue
		}

		p.pending = n
		if final {
			p.scratch = append(p.scratch[:0], record...)
			p.scratch = append(p.scratch, '\n')
			record = p.scratch
		}
		p.record = record
		if mode == promRecordSample {
			p.keyEnd = keyEnd
			p.state = promReaderKey
			return EntrySeries, nil
		}
		*p.eager.l = promlexer{b: record}
		entry, err := p.eager.Next()
		p.state = promReaderResolved
		return entry, err
	}
}

// SeriesKey returns the raw key of the current series.
func (p *promReaderParser) SeriesKey() []byte {
	if p.keyEnd == 0 || (p.state != promReaderKey && p.state != promReaderLabels && p.state != promReaderResolved) {
		return nil
	}
	return p.record[:p.keyEnd]
}

// ParseLabels validates the current key and adds its labels to builder.
func (p *promReaderParser) ParseLabels(builder *labels.ScratchBuilder) error {
	if err := p.parseKey(); err != nil {
		return err
	}
	p.eager.buildLabels(builder)
	return nil
}

func (p *promReaderParser) parseKey() error {
	if p.state == promReaderLabels {
		return nil
	}
	if p.state != promReaderKey {
		return errNoPromSeries
	}

	key := p.SeriesKey()
	if err := p.parseKeyOffsets(key); err == nil {
		p.eager.series = key
		p.state = promReaderLabels
		return nil
	}

	// Keep the eager parser as the authority for malformed input errors.
	p.keyBuf = append(p.keyBuf[:0], key...)
	p.keyBuf = append(p.keyBuf, ' ', '0', '\n')
	*p.eager.l = promlexer{b: p.keyBuf}
	entry, err := p.eager.Next()
	if err != nil {
		return err
	}
	if entry != EntrySeries {
		return fmt.Errorf("expected series key, got entry %d", entry)
	}
	p.eager.series = key
	p.state = promReaderLabels
	return nil
}

func (p *promReaderParser) parseKeyOffsets(key []byte) error {
	start := skipPromWhitespace(key)
	if start == len(key) {
		return errors.New("expected series key")
	}

	p.eager.start = 0
	p.eager.offsets = p.eager.offsets[:0]
	brace := bytes.IndexByte(key[start:], '{')
	if brace < 0 {
		if !validPromMetricName(key[start:]) {
			return errors.New("invalid metric name")
		}
		p.eager.offsets = append(p.eager.offsets, 0, len(key))
		return nil
	}
	brace += start
	if brace > start {
		if !validPromMetricName(key[start:brace]) {
			return errors.New("invalid metric name")
		}
		p.eager.offsets = append(p.eager.offsets, 0, brace)
	} else {
		p.eager.offsets = append(p.eager.offsets, -1, -1)
	}

	quote := 0
	pos := brace + 1
	for {
		pos += skipPromWhitespace(key[pos:])
		if pos >= len(key) {
			return errors.New("incomplete labels")
		}
		if key[pos] == '}' {
			if p.eager.offsets[0] == -1 {
				return errors.New("metric name not set")
			}
			return nil
		}

		nameStart := pos
		var nameEnd int
		quoted := key[pos] == '"'
		if quoted {
			for quote < len(p.quotes) && p.quotes[quote] < pos {
				quote++
			}
			if quote+1 >= len(p.quotes) || p.quotes[quote] != pos {
				return errors.New("incomplete quoted name")
			}
			nameStart, nameEnd = pos+1, p.quotes[quote+1]
			pos = nameEnd + 1
			quote += 2
		} else {
			for pos < len(key) && validPromLabelNameByte(key[pos], pos == nameStart) {
				pos++
			}
			if pos == nameStart {
				return errors.New("invalid label name")
			}
			nameEnd = pos
		}

		pos += skipPromWhitespace(key[pos:])
		if quoted && pos < len(key) && (key[pos] == ',' || key[pos] == '}') {
			if p.eager.offsets[0] != -1 {
				return errors.New("metric name already set")
			}
			p.eager.offsets[0], p.eager.offsets[1] = nameStart, nameEnd
			if key[pos] == '}' {
				return nil
			}
			pos++
			continue
		}

		if pos >= len(key) || key[pos] != '=' {
			return errors.New("expected equal")
		}
		pos++
		pos += skipPromWhitespace(key[pos:])
		if pos >= len(key) || key[pos] != '"' {
			return errors.New("expected label value")
		}
		for quote < len(p.quotes) && p.quotes[quote] < pos {
			quote++
		}
		if quote+1 >= len(p.quotes) || p.quotes[quote] != pos {
			return errors.New("incomplete label value")
		}
		valueEnd := p.quotes[quote+1]
		if !utf8.Valid(key[pos : valueEnd+1]) {
			return errors.New("invalid UTF-8 label value")
		}
		p.eager.offsets = append(p.eager.offsets, nameStart, nameEnd, pos+1, valueEnd)
		pos = valueEnd + 1
		quote += 2
		pos += skipPromWhitespace(key[pos:])
		if pos < len(key) && key[pos] == ',' {
			pos++
		}
	}
}

func validPromMetricName(name []byte) bool {
	if len(name) == 0 {
		return false
	}
	for i, b := range name {
		if (b < 'a' || b > 'z') && (b < 'A' || b > 'Z') && b != '_' && b != ':' && (i == 0 || b < '0' || b > '9') {
			return false
		}
	}
	return true
}

func validPromLabelNameByte(b byte, first bool) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || (!first && b >= '0' && b <= '9')
}

// ParseSeries parses the value and optional timestamp following the current
// key. It does not parse labels when called directly after NextSeries.
func (p *promReaderParser) ParseSeries() (*int64, float64, error) {
	if p.state != promReaderKey && p.state != promReaderLabels {
		return nil, 0, errNoPromSeries
	}

	if p.state == promReaderKey {
		p.eager.offsets = append(p.eager.offsets[:0], 0, 0)
		p.eager.start = 0
	}
	p.eager.series = p.SeriesKey()
	*p.eager.l = promlexer{b: p.record[p.keyEnd:], state: sValue}
	entry, err := p.eager.parseMetricSuffix(p.eager.nextToken())
	if err != nil {
		return nil, 0, err
	}
	if entry != EntrySeries {
		return nil, 0, fmt.Errorf("expected series suffix, got entry %d", entry)
	}
	p.state = promReaderResolved
	_, ts, value := p.eager.Series()
	return ts, value, nil
}

// SkipSeries resolves the current series without validating its key or suffix.
func (p *promReaderParser) SkipSeries() error {
	if p.state != promReaderKey && p.state != promReaderLabels {
		return errNoPromSeries
	}
	p.state = promReaderResolved
	return nil
}

// nextRecord returns the next complete record from the window, together with
// its length, the end of its series key, and its classification. The record
// points into the window and stays valid until the window is released.
//
// The returned record is the final one when the stream ended without a line
// ending, in which case the caller has to terminate it before handing it to
// the eager parser.
func (p *promReaderParser) nextRecord() ([]byte, int, int, promRecordMode, bool, error) {
	p.quotes = p.quotes[:0]
	p.scan = promRecordScan{}

	for {
		window := p.r.Window()
		// A reader error, including EOF, means the window will not grow, so
		// the scan has to make do with the bytes it already has.
		atEOF := p.r.Err() != nil

		n, err := p.scanRecord(window, atEOF)
		if err != nil {
			return nil, 0, 0, 0, false, err
		}
		if n > 0 {
			return window[:n], n, p.scan.keyEnd, p.scan.mode, false, nil
		}

		if !atEOF {
			p.r.Extend()
			continue
		}

		// Bytes buffered before an error are still records, so the error is
		// only reported once they have all been consumed.
		if err := p.r.Err(); !errors.Is(err, io.EOF) {
			return nil, 0, 0, 0, false, err
		}
		if len(window) == 0 {
			return nil, 0, 0, 0, false, io.EOF
		}
		switch p.scan.phase {
		case promScanLabels:
			return nil, 0, 0, 0, false, errIncompletePromLabels
		case promScanName:
			return nil, 0, 0, 0, false, errors.New("incomplete series key")
		}
		return window, len(window), p.scan.keyEnd, p.scan.mode, true, nil
	}
}

// scanRecord advances the scan over window and returns the length of the
// record once it is complete, or zero when more bytes are needed.
func (p *promReaderParser) scanRecord(window []byte, atEOF bool) (int, error) {
	s := &p.scan

	if s.phase == promScanStart {
		mode, needMore := classifyPromRecordPrefix(window, atEOF)
		if needMore {
			return 0, nil
		}
		s.mode = mode
		switch mode {
		case promRecordBlank:
			// A blank record is whitespace up to its line ending, so it is
			// already bounded by the byte that classified it.
			at := skipPromWhitespace(window)
			if at < len(window) && window[at] == '\n' {
				return at + 1, nil
			}
			s.pos = len(window)
			return 0, nil
		case promRecordSample:
			s.pos = skipPromWhitespace(window)
			s.phase = promScanName
		case promRecordComment:
			s.phase = promScanComment
		default:
			s.phase = promScanMetadata
		}
	}

	// The metric name ends at the brace that opens its labels, or at the
	// whitespace or line ending that follows an unlabeled name. A brace can
	// only open labels here, because whitespace ends the name first.
	if s.phase == promScanName {
		at := indexPromDelim4(window[s.pos:], '{', ' ', '\t', '\n')
		if at < 0 {
			s.pos = len(window)
			return 0, nil
		}
		s.pos += at
		switch window[s.pos] {
		case '{':
			s.pos++
			s.phase = promScanLabels
		case ' ', '\t':
			s.keyEnd = s.pos
			s.phase = promScanSuffix
		case '\n':
			s.keyEnd = s.pos
			return s.pos + 1, nil
		}
	}

	// Only the label section needs quote and escape state, because a quoted
	// label value may contain a brace or a line ending.
	if s.phase == promScanLabels {
		var term byte
		s.pos, p.quotes, s.inQuote, s.escaped, term = scanPromLabelSection(window, s.pos, s.inQuote, s.escaped, p.quotes)
		switch term {
		case '}':
			s.keyEnd = s.pos
			s.phase = promScanSuffix
		case '\n':
			return 0, errIncompletePromLabels
		default:
			return 0, nil
		}
	}

	// Neither a value, a timestamp nor a comment can contain a line ending,
	// so the rest of the record is one delimiter search.
	if s.phase == promScanSuffix || s.phase == promScanComment {
		if at := bytes.IndexByte(window[s.pos:], '\n'); at >= 0 {
			return s.pos + at + 1, nil
		}
		s.pos = len(window)
		return 0, nil
	}

	// A quoted metric name in HELP or TYPE may contain a line ending, so
	// metadata is tracked byte by byte. It is rare next to samples.
	for s.pos < len(window) {
		b := window[s.pos]
		s.pos++
		if s.inQuote {
			switch {
			case s.escaped:
				s.escaped = false
			case b == '\\':
				s.escaped = true
			case b == '"':
				s.inQuote = false
			}
			continue
		}
		switch b {
		case '"':
			if metadataMetricQuote(window, s.pos-1) {
				s.inQuote = true
			}
		case '\n':
			return s.pos, nil
		}
	}
	return 0, nil
}

type promRecordMode uint8

const (
	promRecordBlank promRecordMode = iota
	promRecordSample
	promRecordComment
	promRecordMetadata
)

var errIncompletePromLabels = errors.New("incomplete labeled series key")

// classifyPromRecordPrefix reports what kind of record starts the window. It
// also reports when the window is too short to tell, so that a HELP or TYPE
// keyword split across reads is not mistaken for a comment.
func classifyPromRecordPrefix(record []byte, atEOF bool) (promRecordMode, bool) {
	at := skipPromWhitespace(record)
	if at == len(record) {
		// Trailing whitespace is a blank record only if nothing follows it.
		return promRecordBlank, !atEOF
	}
	switch record[at] {
	case '\n':
		return promRecordBlank, false
	case '#':
	default:
		return promRecordSample, false
	}

	rest := record[at+1:]
	space := skipPromWhitespace(rest)
	if space == len(rest) && !atEOF {
		return promRecordComment, true
	}
	if space == 0 {
		return promRecordComment, false
	}
	rest = rest[space:]
	for _, keyword := range promMetadataKeywords {
		if len(rest) <= len(keyword) {
			if !atEOF && bytes.HasPrefix(keyword, rest) {
				return promRecordComment, true
			}
			continue
		}
		if bytes.HasPrefix(rest, keyword) && (rest[len(keyword)] == ' ' || rest[len(keyword)] == '\t') {
			return promRecordMetadata, false
		}
	}
	return promRecordComment, false
}

var promMetadataKeywords = [][]byte{[]byte("HELP"), []byte("TYPE")}

func metadataMetricQuote(record []byte, quote int) bool {
	prefix := record[:quote]
	prefix = prefix[skipPromWhitespace(prefix):]
	if len(prefix) == 0 || prefix[0] != '#' {
		return false
	}
	prefix = prefix[1:]
	prefix = prefix[skipPromWhitespace(prefix):]
	for _, keyword := range [][]byte{[]byte("HELP"), []byte("TYPE")} {
		if bytes.HasPrefix(prefix, keyword) {
			return len(bytes.TrimSpace(prefix[len(keyword):])) == 0
		}
	}
	return false
}

func skipPromWhitespace(b []byte) int {
	for i, c := range b {
		if c != ' ' && c != '\t' {
			return i
		}
	}
	return len(b)
}

func (p *promReaderParser) Series() ([]byte, *int64, float64) { return p.eager.Series() }
func (p *promReaderParser) Histogram() ([]byte, *int64, *histogram.Histogram, *histogram.FloatHistogram) {
	return p.eager.Histogram()
}
func (p *promReaderParser) Help() ([]byte, []byte)             { return p.eager.Help() }
func (p *promReaderParser) Type() ([]byte, model.MetricType)   { return p.eager.Type() }
func (p *promReaderParser) Unit() ([]byte, []byte)             { return p.eager.Unit() }
func (p *promReaderParser) Comment() []byte                    { return p.eager.Comment() }
func (p *promReaderParser) Labels(l *labels.Labels)            { p.eager.Labels(l) }
func (p *promReaderParser) Exemplar(e *exemplar.Exemplar) bool { return p.eager.Exemplar(e) }
func (p *promReaderParser) StartTimestamp() int64              { return p.eager.StartTimestamp() }
