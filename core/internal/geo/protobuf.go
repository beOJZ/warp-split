package geo

import (
	"encoding/binary"
	"errors"
)

var (
	errTruncated  = errors.New("protobuf: unexpected EOF")
	errBadWire    = errors.New("protobuf: unsupported wire type")
	errBadVarint  = errors.New("protobuf: invalid varint")
)

type pbReader struct {
	buf []byte
	pos int
}

func newPBReader(b []byte) *pbReader {
	return &pbReader{buf: b}
}

func (r *pbReader) eof() bool {
	return r.pos >= len(r.buf)
}

func (r *pbReader) readVarint() (uint64, error) {
	v, n := binary.Uvarint(r.buf[r.pos:])
	if n == 0 {
		return 0, errTruncated
	}
	if n < 0 {
		return 0, errBadVarint
	}
	r.pos += n
	return v, nil
}

func (r *pbReader) readTag() (fieldNum int, wireType int, err error) {
	v, err := r.readVarint()
	if err != nil {
		return 0, 0, err
	}
	return int(v >> 3), int(v & 0x7), nil
}

func (r *pbReader) readBytes() ([]byte, error) {
	n, err := r.readVarint()
	if err != nil {
		return nil, err
	}
	if n > uint64(len(r.buf)-r.pos) {
		return nil, errTruncated
	}
	start := r.pos
	r.pos += int(n)
	return r.buf[start:r.pos], nil
}

func (r *pbReader) skipField(wireType int) error {
	switch wireType {
	case 0: // varint
		_, err := r.readVarint()
		return err
	case 1: // 64-bit
		if len(r.buf)-r.pos < 8 {
			return errTruncated
		}
		r.pos += 8
		return nil
	case 2: // length-delimited
		_, err := r.readBytes()
		return err
	case 5: // 32-bit
		if len(r.buf)-r.pos < 4 {
			return errTruncated
		}
		r.pos += 4
		return nil
	default:
		return errBadWire
	}
}
