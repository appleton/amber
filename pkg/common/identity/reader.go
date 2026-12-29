package identity

import (
	"bufio"
	"bytes"
	"io"
)

// Reader canonicalizes complete JSON-lines frames without another goroutine.
// Its lifetime and cancellation remain those of the underlying process pipe.
func Reader(input io.Reader) io.Reader {
	return &reader{input: bufio.NewReader(input)}
}

type reader struct {
	input   *bufio.Reader
	pending bytes.Reader
	err     error
}

func (r *reader) Read(buf []byte) (int, error) {
	if r.pending.Len() == 0 {
		if r.err != nil {
			return 0, r.err
		}
		frame, err := r.input.ReadBytes('\n')
		r.err = err
		if len(frame) == 0 {
			return 0, err
		}
		converted := JSON(frame)
		if frame[len(frame)-1] == '\n' && !bytes.HasSuffix(converted, []byte{'\n'}) {
			converted = append(converted, '\n')
		}
		r.pending.Reset(converted)
	}
	return r.pending.Read(buf)
}
