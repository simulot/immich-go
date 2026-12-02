package exif

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"time"
)

func findQuickTimeAtom(r io.Reader, target string, topLevel bool) (io.Reader, error) {
	seeker, _ := r.(io.Seeker)
	if seeker != nil {
		// Pipes can implement Seek without supporting it.
		if _, err := seeker.Seek(0, io.SeekCurrent); err != nil {
			seeker = nil
		}
	}

	var header [16]byte
	for {
		if _, err := io.ReadFull(r, header[:8]); err != nil {
			return nil, fmt.Errorf("find %s atom: %w", target, err)
		}

		kind := string(header[4:8])
		size := uint64(binary.BigEndian.Uint32(header[:4]))
		headerSize := uint64(8)
		switch size {
		case 0:
			// Only a top-level atom can extend to the end of the file.
			if !topLevel {
				return nil, fmt.Errorf("invalid zero size for nested %s atom", kind)
			}
			if kind == target {
				return r, nil
			}
			return nil, fmt.Errorf("find %s atom: %w", target, io.EOF)
		case 1:
			if _, err := io.ReadFull(r, header[8:]); err != nil {
				return nil, fmt.Errorf("read extended size for %s atom: %w", kind, err)
			}
			size = binary.BigEndian.Uint64(header[8:])
			headerSize = 16
		}

		if size < headerSize || size-headerSize > math.MaxInt64 {
			return nil, fmt.Errorf("invalid size %d for %s atom", size, kind)
		}
		payloadSize := int64(size - headerSize)
		if parent, ok := r.(*io.LimitedReader); ok && payloadSize > parent.N {
			return nil, fmt.Errorf("%s atom exceeds its parent: %w", kind, io.ErrUnexpectedEOF)
		}
		if kind == target {
			return io.LimitReader(r, payloadSize), nil
		}

		// Local files can skip large media payloads without reading them.
		var err error
		if seeker != nil {
			_, err = seeker.Seek(payloadSize, io.SeekCurrent)
		} else {
			_, err = io.CopyN(io.Discard, r, payloadSize)
		}
		if err != nil {
			return nil, fmt.Errorf("skip %s atom: %w", kind, err)
		}
	}
}

type movieHeader struct {
	creationTime     time.Time
	modificationTime time.Time
}

func decodeMvhdAtom(r io.Reader) (movieHeader, error) {
	// Version 1 has 64-bit creation, modification, and duration fields.
	var payload [112]byte
	if _, err := io.ReadFull(r, payload[:4]); err != nil {
		return movieHeader{}, err
	}
	switch payload[0] {
	case 0:
		if _, err := io.ReadFull(r, payload[4:100]); err != nil {
			return movieHeader{}, err
		}
		return movieHeader{
			creationTime:     quickTimeDate(uint64(binary.BigEndian.Uint32(payload[4:8]))),
			modificationTime: quickTimeDate(uint64(binary.BigEndian.Uint32(payload[8:12]))),
		}, nil
	case 1:
		if _, err := io.ReadFull(r, payload[4:]); err != nil {
			return movieHeader{}, err
		}
		return movieHeader{
			creationTime:     quickTimeDate(binary.BigEndian.Uint64(payload[4:12])),
			modificationTime: quickTimeDate(binary.BigEndian.Uint64(payload[12:20])),
		}, nil
	default:
		return movieHeader{}, fmt.Errorf("unsupported mvhd version %d", payload[0])
	}
}

func quickTimeDate(timestamp uint64) time.Time {
	const epochOffset = 2082844800    // Seconds from January 1, 1904 to the Unix epoch.
	const maxTimestamp = 255485145599 // December 31, 9999, the last day with a four-digit year.
	if timestamp > maxTimestamp {
		return time.Time{}
	}
	return time.Unix(int64(timestamp)-epochOffset, 0).UTC()
}
