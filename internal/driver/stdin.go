package driver

import (
	"encoding/binary"
	"fmt"
	"io"
)

const stdinChunkSize = 32 * 1024

// WriteStdinFrames sends bounded byte chunks followed by a zero-length EOF frame.
// Terminate the stream even if the input reader fails, so the guest can finish.
func WriteStdinFrames(dst io.Writer, src io.Reader) error {
	var frame [4 + stdinChunkSize]byte
	for {
		n, readErr := src.Read(frame[4:])
		if n > 0 {
			binary.BigEndian.PutUint32(frame[:4], uint32(n))
			if _, err := dst.Write(frame[:4+n]); err != nil {
				return err
			}
		}
		if readErr != nil {
			binary.BigEndian.PutUint32(frame[:4], 0)
			if _, err := dst.Write(frame[:4]); err != nil {
				return err
			}
			if readErr == io.EOF {
				return nil
			}
			return readErr
		}
	}
}

// ReadStdinFrames copies stdin bytes until the explicit EOF frame.
func ReadStdinFrames(dst io.Writer, src io.Reader) error {
	var header [4]byte
	var payload [stdinChunkSize]byte
	for {
		if _, err := io.ReadFull(src, header[:]); err != nil {
			return fmt.Errorf("read stdin frame header: %w", err)
		}
		size := binary.BigEndian.Uint32(header[:])
		if size == 0 {
			return nil
		}
		if size > stdinChunkSize {
			return fmt.Errorf("invalid stdin frame size %d", size)
		}
		if _, err := io.ReadFull(src, payload[:size]); err != nil {
			return fmt.Errorf("read stdin frame payload: %w", err)
		}
		if _, err := dst.Write(payload[:size]); err != nil {
			return err
		}
	}
}
