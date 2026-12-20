// Copyright 2024 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package utils

import (
	"bytes"
	"errors"
	"io"
	"sync"
)

const copyLineReadBufferSize = 16 * 1024

var copyLineReadBuffers = sync.Pool{
	New: func() any { return new([copyLineReadBufferSize]byte) },
}

// CopyLineByLine writes each line, including its newline, in chunks no larger
// than maxSize. A final unterminated line is flushed on EOF. maxSize must be positive.
func CopyLineByLine(dst io.Writer, src io.Reader, maxSize int) error {
	if maxSize <= 0 {
		return errors.New("maximum line size must be positive")
	}

	buffer := copyLineReadBuffers.Get().(*[copyLineReadBufferSize]byte)
	defer copyLineReadBuffers.Put(buffer)
	readBuf := buffer[:min(maxSize, len(buffer))]
	var pending []byte

	for {
		n, err := src.Read(readBuf)
		for data := readBuf[:n]; len(data) > 0; {
			chunk := data[:min(len(data), maxSize-len(pending))]
			newline := bytes.IndexByte(chunk, '\n')
			if newline >= 0 {
				chunk = chunk[:newline+1]
			}
			data = data[len(chunk):]

			if newline < 0 && len(pending)+len(chunk) < maxSize {
				pending = append(pending, chunk...)
				break
			}

			// Write directly from readBuf unless the chunk spans multiple reads.
			if len(pending) > 0 {
				pending = append(pending, chunk...)
				chunk = pending
			}
			if _, writeErr := dst.Write(chunk); writeErr != nil {
				return writeErr
			}
			pending = pending[:0]
		}

		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}

	if len(pending) > 0 {
		_, err := dst.Write(pending)
		return err
	}
	return nil
}
