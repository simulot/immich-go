package exif

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

func TestMP4CaptureDate(t *testing.T) {
	capture := time.Date(2026, 11, 23, 4, 41, 2, 0, time.UTC)
	modified := capture.Add(time.Hour)
	decoy := time.Date(2007, 3, 29, 11, 10, 14, 0, time.UTC)
	future := time.Date(2045, 5, 17, 15, 40, 19, 0, time.UTC)

	header := testMovieHeader(0, capture, modified)
	movie := testQuickTimeAtom("moov", header)
	media := testQuickTimeAtom("mdat", testMovieHeader(0, decoy, decoy))

	extendedMedia := append(testExtendedMediaHeader(uint64(len(media)+8)), media[8:]...)

	movieToEOF := bytes.Clone(movie)
	binary.BigEndian.PutUint32(movieToEOF, 0)

	mediaToEOF := bytes.Clone(media)
	binary.BigEndian.PutUint32(mediaToEOF, 0)

	invalidChild := bytes.Clone(header)
	binary.BigEndian.PutUint32(invalidChild, uint32(len(invalidChild)+8))

	unknownVersion := bytes.Clone(header)
	unknownVersion[8] = 2

	tests := []struct {
		name      string
		extension string
		file      []byte
		stream    bool
		want      time.Time
		wantErr   bool
	}{
		{
			name:      "ignore a movie header inside media data",
			extension: ".MP4",
			file:      bytes.Join([][]byte{media, movie}, nil),
			want:      capture,
		},
		{
			name:      "read an extended-size media box from a stream",
			extension: ".MOV",
			file:      bytes.Join([][]byte{extendedMedia, movie}, nil),
			stream:    true,
			want:      capture,
		},
		{
			name:      "prefer creation time to modification time",
			extension: ".MP4",
			file:      movie,
			want:      capture,
		},
		{
			name:      "read all 64 bits of a version 1 date",
			extension: ".MOV",
			file:      testQuickTimeAtom("moov", testMovieHeader(1, future, future.Add(time.Hour))),
			want:      future,
		},
		{
			name:      "read a movie box that extends to EOF",
			extension: ".MP4",
			file:      movieToEOF,
			want:      capture,
		},
		{
			name:      "use modification time when creation is missing",
			extension: ".MP4",
			file:      testQuickTimeAtom("moov", testMovieHeader(0, time.Time{}, modified)),
			want:      modified,
		},
		{
			name:      "keep an absent date unset for import fallback",
			extension: ".MP4",
			file:      testQuickTimeAtom("moov", testMovieHeader(0, time.Time{}, time.Time{})),
		},
		{
			name:      "reject a file with only a decoy header",
			extension: ".MP4",
			file:      mediaToEOF,
			wantErr:   true,
		},
		{
			name:      "reject a child that exceeds the movie box",
			extension: ".MP4",
			file:      testQuickTimeAtom("moov", invalidChild),
			wantErr:   true,
		},
		{
			name:      "reject a truncated movie header",
			extension: ".MP4",
			file:      movie[:len(movie)-1],
			wantErr:   true,
		},
		{
			name:      "reject an unsupported movie header version",
			extension: ".MP4",
			file:      testQuickTimeAtom("moov", unknownVersion),
			wantErr:   true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var input io.Reader = bytes.NewReader(test.file)
			if test.stream {
				input = io.LimitReader(input, int64(len(test.file)))
			}
			metadata, err := GetMetaData(input, test.extension, time.UTC)
			if test.wantErr {
				if err == nil {
					t.Fatalf("GetMetaData() returned %+v, want an error", metadata)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !metadata.DateTaken.Equal(test.want) {
				t.Errorf("capture date = %v, want %v", metadata.DateTaken.UTC(), test.want)
			}
		})
	}
}

func testQuickTimeAtom(kind string, payload []byte) []byte {
	atom := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(atom, uint32(len(atom)))
	copy(atom[4:8], kind)
	copy(atom[8:], payload)
	return atom
}

func testMovieHeader(version byte, created, modified time.Time) []byte {
	epoch := time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	var creationTime, modificationTime uint64
	if !created.IsZero() {
		creationTime = uint64(created.Unix() - epoch.Unix())
	}
	if !modified.IsZero() {
		modificationTime = uint64(modified.Unix() - epoch.Unix())
	}

	payload := make([]byte, 100)
	if version == 1 {
		payload = make([]byte, 112)
		binary.BigEndian.PutUint64(payload[4:12], creationTime)
		binary.BigEndian.PutUint64(payload[12:20], modificationTime)
	} else {
		binary.BigEndian.PutUint32(payload[4:8], uint32(creationTime))
		binary.BigEndian.PutUint32(payload[8:12], uint32(modificationTime))
	}
	payload[0] = version
	return testQuickTimeAtom("mvhd", payload)
}

func TestMP4CaptureDateFromPipe(t *testing.T) {
	capture := time.Date(2026, 11, 23, 4, 41, 2, 0, time.UTC)
	input, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	defer writer.Close()

	media := testQuickTimeAtom("mdat", []byte("media payload"))
	movie := testQuickTimeAtom("moov", testMovieHeader(0, capture, capture))
	if _, err := writer.Write(append(media, movie...)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	metadata, err := GetMetaData(input, ".MP4", time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if !metadata.DateTaken.Equal(capture) {
		t.Errorf("capture date = %v, want %v", metadata.DateTaken, capture)
	}
}

func TestMP4CaptureDateAfterLargeMediaBox(t *testing.T) {
	const mediaSize = 5 << 30
	capture := time.Date(2026, 11, 23, 4, 41, 2, 0, time.UTC)
	movie := testQuickTimeAtom("moov", testMovieHeader(0, capture, capture))
	file := sparseMP4Fixture{
		header:      testExtendedMediaHeader(mediaSize),
		movie:       movie,
		movieOffset: mediaSize,
	}
	input := io.NewSectionReader(file, 0, mediaSize+int64(len(movie)))

	metadata, err := GetMetaData(input, ".MP4", time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if !metadata.DateTaken.Equal(capture) {
		t.Errorf("capture date = %v, want %v", metadata.DateTaken, capture)
	}
}

// sparseMP4Fixture models a large media box whose payload must be skipped by seeking.
type sparseMP4Fixture struct {
	header      []byte
	movie       []byte
	movieOffset int64
}

func (f sparseMP4Fixture) ReadAt(buf []byte, offset int64) (int, error) {
	if offset < int64(len(f.header)) {
		return bytes.NewReader(f.header).ReadAt(buf, offset)
	}
	if offset >= f.movieOffset {
		return bytes.NewReader(f.movie).ReadAt(buf, offset-f.movieOffset)
	}
	return 0, errors.New("read inside media payload")
}

func testExtendedMediaHeader(size uint64) []byte {
	header := make([]byte, 16)
	binary.BigEndian.PutUint32(header, 1)
	copy(header[4:8], "mdat")
	binary.BigEndian.PutUint64(header[8:16], size)
	return header
}
