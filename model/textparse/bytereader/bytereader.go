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

// Package bytereader provides a sliding byte window over an io.Reader.
package bytereader

import "io"

const defaultSize = 4 * 1024

// Reader provides a sliding window over an io.Reader.
type Reader struct {
	data   []byte
	offset int
	r      io.Reader
	err    error
}

// New returns a reader with an initially empty window. A non-positive size
// selects the default buffer size.
func New(r io.Reader, size int) *Reader {
	if size <= 0 {
		size = defaultSize
	}
	return &Reader{data: make([]byte, 0, size), r: r}
}

// Reset prepares r to read from reader while retaining its buffer.
func (r *Reader) Reset(reader io.Reader) {
	r.data = r.data[:0]
	r.offset = 0
	r.r = reader
	r.err = nil
}

// Window returns the currently buffered, unreleased bytes. The returned slice
// is invalid after Extend or Release.
func (r *Reader) Window() []byte {
	return r.data[r.offset:]
}

// Extend reads more bytes into the window and returns the number read. Bytes
// returned together with an error remain available in Window.
func (r *Reader) Extend() int {
	if r.err != nil {
		return 0
	}

	if r.offset > 0 {
		copy(r.data, r.data[r.offset:])
		r.data = r.data[:len(r.data)-r.offset]
		r.offset = 0
	}
	if len(r.data) == cap(r.data) {
		capacity := max(2*cap(r.data), defaultSize)
		data := make([]byte, len(r.data), capacity)
		copy(data, r.data)
		r.data = data
	}

	oldLen := len(r.data)
	r.data = r.data[:cap(r.data)]
	n, err := r.r.Read(r.data[oldLen:])
	r.data = r.data[:oldLen+n]
	if err != nil {
		r.err = err
	} else if n == 0 {
		r.err = io.ErrNoProgress
	}
	return n
}

// Release removes n bytes from the beginning of the window.
func (r *Reader) Release(n int) {
	if n < 0 || n > len(r.Window()) {
		panic("bytereader: release outside window")
	}
	r.offset += n
}

// Err returns the first error from the underlying reader.
func (r *Reader) Err() error {
	return r.err
}
