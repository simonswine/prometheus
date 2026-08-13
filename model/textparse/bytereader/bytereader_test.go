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

package bytereader

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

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

func TestReaderCompactsBeforeReading(t *testing.T) {
	r := New(strings.NewReader("abcdef"), 4)
	require.Equal(t, 4, r.Extend())
	require.Equal(t, []byte("abcd"), r.Window())

	r.Release(3)
	require.Equal(t, 2, r.Extend())
	require.Equal(t, []byte("def"), r.Window())
}

func TestReaderGrowsForUnreleasedData(t *testing.T) {
	r := New(strings.NewReader("abcdef"), 2)
	require.Equal(t, 2, r.Extend())
	require.Equal(t, 4, r.Extend())
	require.Equal(t, []byte("abcdef"), r.Window())
}

func TestReaderPreservesDataReturnedWithError(t *testing.T) {
	wantErr := errors.New("read failed")
	r := New(&dataErrorReader{data: []byte("abc"), err: wantErr}, 4)

	require.Equal(t, 3, r.Extend())
	require.Equal(t, []byte("abc"), r.Window())
	require.ErrorIs(t, r.Err(), wantErr)
	require.Zero(t, r.Extend())
}

func TestReaderReset(t *testing.T) {
	r := New(strings.NewReader("abc"), 4)
	require.Equal(t, 3, r.Extend())
	r.Release(2)
	require.Zero(t, r.Extend())
	require.ErrorIs(t, r.Err(), io.EOF)

	r.Reset(strings.NewReader("defgh"))
	require.NoError(t, r.Err())
	require.Empty(t, r.Window())
	require.Equal(t, 4, r.Extend())
	require.Equal(t, []byte("defg"), r.Window())
}
