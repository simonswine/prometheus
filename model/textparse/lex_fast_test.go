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
	"testing"
)

func TestLexerNameFastPathContracts(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		state     int
		open      bool
		wantToken token
		wantBuf   string
		wantState int
		wantEOF   bool
	}{
		{
			name: "prom metric", input: "http_requests_total_with_a_long_descriptive_name{",
			wantToken: tMName, wantBuf: "http_requests_total_with_a_long_descriptive_name", wantState: sValue,
		},
		{
			name: "prom metadata metric", input: "http_requests_total_with_a_long_descriptive_name ", state: sMeta1,
			wantToken: tMName, wantBuf: "http_requests_total_with_a_long_descriptive_name", wantState: sMeta2,
		},
		{
			name: "prom label", input: "a_long_label_name_with_many_descriptive_parts=", state: sLabels,
			wantToken: tLName, wantBuf: "a_long_label_name_with_many_descriptive_parts", wantState: sLabels,
		},
		{
			name: "openmetrics exemplar label", input: "a_long_exemplar_label_name_with_many_parts=", state: sExemplar, open: true,
			wantToken: tLName, wantBuf: "a_long_exemplar_label_name_with_many_parts", wantState: sExemplar,
		},
		{
			name: "openmetrics metric EOF", input: "a_very_long_metric_name_that_reaches_physical_eof", open: true,
			wantToken: tMName, wantBuf: "a_very_long_metric_name_that_reaches_physical_eof", wantState: sValue, wantEOF: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.open {
				lexer := &openMetricsLexer{b: []byte(tc.input), state: tc.state}
				if got := lexer.Lex(); got != tc.wantToken {
					t.Fatalf("token = %v, want %v", got, tc.wantToken)
				}
				if got := string(lexer.buf()); got != tc.wantBuf {
					t.Fatalf("buffer = %q, want %q", got, tc.wantBuf)
				}
				if lexer.state != tc.wantState {
					t.Fatalf("state = %d, want %d", lexer.state, tc.wantState)
				}
				if tc.wantEOF != (lexer.err == io.EOF) {
					t.Fatalf("error = %v, want EOF=%t", lexer.err, tc.wantEOF)
				}
				return
			}

			lexer := &promlexer{b: []byte(tc.input), state: tc.state}
			if got := lexer.Lex(); got != tc.wantToken {
				t.Fatalf("token = %v, want %v", got, tc.wantToken)
			}
			if got := string(lexer.buf()); got != tc.wantBuf {
				t.Fatalf("buffer = %q, want %q", got, tc.wantBuf)
			}
			if lexer.state != tc.wantState {
				t.Fatalf("state = %d, want %d", lexer.state, tc.wantState)
			}
		})
	}
}

func TestLexerValueFastPathContracts(t *testing.T) {
	t.Run("prom value", func(t *testing.T) {
		lexer := &promlexer{b: []byte("1234567890.1234567890e+123 "), state: sValue}
		if got := lexer.Lex(); got != tValue || string(lexer.buf()) != "1234567890.1234567890e+123" || lexer.state != sTimestamp {
			t.Fatalf("token=%v buffer=%q state=%d", got, lexer.buf(), lexer.state)
		}
	})
	t.Run("prom timestamp", func(t *testing.T) {
		lexer := &promlexer{b: []byte("1234567890123456789012345678901234567890\n"), state: sTimestamp}
		if got := lexer.Lex(); got != tTimestamp || string(lexer.buf()) != "1234567890123456789012345678901234567890" {
			t.Fatalf("token=%v buffer=%q", got, lexer.buf())
		}
	})
	t.Run("openmetrics value", func(t *testing.T) {
		lexer := &openMetricsLexer{b: []byte(" 1234567890.1234567890e+123 "), state: sValue}
		if got := lexer.Lex(); got != tValue || string(lexer.buf()) != " 1234567890.1234567890e+123" || lexer.state != sTimestamp {
			t.Fatalf("token=%v buffer=%q state=%d", got, lexer.buf(), lexer.state)
		}
	})
	t.Run("openmetrics timestamp", func(t *testing.T) {
		lexer := &openMetricsLexer{b: []byte(" 1234567890123456789012345678901234567890\n"), state: sTimestamp}
		if got := lexer.Lex(); got != tTimestamp || string(lexer.buf()) != " 1234567890123456789012345678901234567890" {
			t.Fatalf("token=%v buffer=%q", got, lexer.buf())
		}
	})
	t.Run("openmetrics exemplar prefix", func(t *testing.T) {
		lexer := &openMetricsLexer{b: []byte(" # {trace_id=\"abc\"}"), state: sTimestamp}
		if got := lexer.Lex(); got != tComment || string(lexer.buf()) != " # {" || lexer.state != sExemplar {
			t.Fatalf("token=%v buffer=%q state=%d", got, lexer.buf(), lexer.state)
		}
	})
}

func TestLexerTextFastPathContracts(t *testing.T) {
	t.Run("prom label value", func(t *testing.T) {
		input := `"a long unescaped label value that spans several SIMD lanes"}`
		lexer := &promlexer{b: []byte(input), state: sLValue}
		if got := lexer.Lex(); got != tLValue || string(lexer.buf()) != input[:len(input)-1] || lexer.state != sLabels {
			t.Fatalf("token=%v buffer=%q state=%d", got, lexer.buf(), lexer.state)
		}
	})
	t.Run("prom escaped label fallback", func(t *testing.T) {
		input := `"a long label value with an escaped quote \" and more text"}`
		lexer := &promlexer{b: []byte(input), state: sLValue}
		if got := lexer.Lex(); got != tLValue || string(lexer.buf()) != input[:len(input)-1] || lexer.state != sLabels {
			t.Fatalf("token=%v buffer=%q state=%d", got, lexer.buf(), lexer.state)
		}
	})
	t.Run("prom trailing NUL fallback", func(t *testing.T) {
		input := "\"value\"\x00}"
		lexer := &promlexer{b: []byte(input), state: sLValue}
		if got := lexer.Lex(); got != tLValue || string(lexer.buf()) != "\"value\"\x00" || lexer.i != 8 || lexer.state != sLabels {
			t.Fatalf("token=%v buffer=%q index=%d state=%d", got, lexer.buf(), lexer.i, lexer.state)
		}
	})
	t.Run("prom metadata", func(t *testing.T) {
		lexer := &promlexer{b: []byte("a long metadata description that spans more than one SIMD lane\n"), state: sMeta2}
		if got := lexer.Lex(); got != tText || string(lexer.buf()) != "a long metadata description that spans more than one SIMD lane" || lexer.state != sInit {
			t.Fatalf("token=%v buffer=%q state=%d", got, lexer.buf(), lexer.state)
		}
	})
	t.Run("prom comment", func(t *testing.T) {
		lexer := &promlexer{b: []byte("a long comment that spans more than one SIMD lane\n"), state: sComment}
		if got := lexer.consumeComment(); got != tComment || string(lexer.buf()) != "a long comment that spans more than one SIMD lane" || lexer.state != sInit {
			t.Fatalf("token=%v buffer=%q state=%d", got, lexer.buf(), lexer.state)
		}
	})
}
