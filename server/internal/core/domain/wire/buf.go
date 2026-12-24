// Package wire is the binary protocol shared by server and clients.
// client/src/protocol.ts mirrors it; the wire golden test guards the pair.
package wire

import (
	"encoding/binary"
	"errors"
)

// ErrShort is returned when a message ends before all fields are read.
var ErrShort = errors.New("wire: message truncated")

// Writer appends little-endian fields and varints to a byte slice.
type Writer struct{ B []byte }

func (w *Writer) U8(v uint8)   { w.B = append(w.B, v) }
func (w *Writer) U16(v uint16) { w.B = binary.LittleEndian.AppendUint16(w.B, v) }
func (w *Writer) U32(v uint32) { w.B = binary.LittleEndian.AppendUint32(w.B, v) }
func (w *Writer) Uv(v uint64)  { w.B = binary.AppendUvarint(w.B, v) }

// Zz writes a zig-zag encoded signed varint.
func (w *Writer) Zz(v int64) { w.B = binary.AppendVarint(w.B, v) }

// Str writes a length-prefixed string.
func (w *Writer) Str(s string) {
	w.Uv(uint64(len(s)))
	w.B = append(w.B, s...)
}

// Reader consumes fields; the first error sticks and later reads return zero.
type Reader struct {
	B   []byte
	Err error
}

func (r *Reader) fail() { r.Err, r.B = ErrShort, nil }

func (r *Reader) U8() uint8 {
	if r.Err != nil || len(r.B) < 1 {
		r.fail()
		return 0
	}
	v := r.B[0]
	r.B = r.B[1:]
	return v
}

func (r *Reader) U16() uint16 {
	if r.Err != nil || len(r.B) < 2 {
		r.fail()
		return 0
	}
	v := binary.LittleEndian.Uint16(r.B)
	r.B = r.B[2:]
	return v
}

func (r *Reader) U32() uint32 {
	if r.Err != nil || len(r.B) < 4 {
		r.fail()
		return 0
	}
	v := binary.LittleEndian.Uint32(r.B)
	r.B = r.B[4:]
	return v
}

func (r *Reader) Uv() uint64 {
	if r.Err != nil {
		return 0
	}
	v, n := binary.Uvarint(r.B)
	if n <= 0 {
		r.fail()
		return 0
	}
	r.B = r.B[n:]
	return v
}

func (r *Reader) Zz() int64 {
	if r.Err != nil {
		return 0
	}
	v, n := binary.Varint(r.B)
	if n <= 0 {
		r.fail()
		return 0
	}
	r.B = r.B[n:]
	return v
}

// Str reads a length-prefixed string of at most max bytes.
func (r *Reader) Str(max int) string {
	n := r.Uv()
	if r.Err != nil || n > uint64(max) || n > uint64(len(r.B)) {
		r.fail()
		return ""
	}
	s := string(r.B[:n])
	r.B = r.B[n:]
	return s
}

// Blob writes a length-prefixed byte string.
func (w *Writer) Blob(b []byte) {
	w.Uv(uint64(len(b)))
	w.B = append(w.B, b...)
}

// Blob reads a length-prefixed byte string of at most max bytes. The result
// aliases the input.
func (r *Reader) Blob(max int) []byte {
	n := r.Uv()
	if r.Err != nil || n > uint64(max) || n > uint64(len(r.B)) {
		r.fail()
		return nil
	}
	b := r.B[:n:n]
	r.B = r.B[n:]
	return b
}
