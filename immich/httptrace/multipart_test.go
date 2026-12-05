package httptrace

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

func TestMultipartTraceStreamsFilePreviews(t *testing.T) {
	const fileSize = 4 << 20
	req, written := syntheticMultipartRequest(t, fileSize)
	trace := NewTracer(io.Discard).newRoundTripTrace(1, 1)

	wireHash := sha256.New()
	body := trace.Request(req)
	if _, err := io.Copy(wireHash, body); err != nil {
		t.Fatal(err)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	if want := <-written; !bytes.Equal(wireHash.Sum(nil), want) {
		t.Fatal("multipart wire bytes changed while tracing")
	}

	// Multipart trace output should not require keeping the raw upload.
	buffered := len(trace.req.body.Bytes())
	output := trace.req.String()
	if buffered > 8<<10 {
		t.Errorf("retained %d raw bytes for %d file bytes", buffered, fileSize)
	}
	for _, want := range []string{
		"X-Api-Key: abcd***wxyz",
		"name=\"assetData\"; filename=\"synthetic.bin\"",
		"... (4193280 more bytes)",
		"field-after-file",
		"name=\"sidecarData\"; filename=\"synthetic.xmp\"",
		"sidecar-preview",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("trace is missing %q", want)
		}
	}
	for _, unwanted := range []string{"abcd-synthetic-key-wxyz", "TAIL-END"} {
		if strings.Contains(output, unwanted) {
			t.Errorf("trace included %q", unwanted)
		}
	}
	if repeat := trace.req.String(); !strings.HasSuffix(repeat, "Body:\n  (empty)\n") {
		t.Errorf("a repeated trace did not report the consumed body:\n%s", repeat)
	}
}

func TestMultipartTracePreservesBodyErrors(t *testing.T) {
	readErr := errors.New("synthetic read failure")
	closeErr := errors.New("synthetic close failure")
	const partial = "--test\r\nContent-Disposition: form-data; filename=\"synthetic.bin\"\r\n\r\npartial"
	req, err := http.NewRequest(http.MethodPost, "http://example.invalid/assets", &bodyWithErrors{
		reader:   strings.NewReader(partial),
		readErr:  readErr,
		closeErr: closeErr,
	})
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "multipart/form-data; boundary=test")
	trace := NewTracer(io.Discard).newRoundTripTrace(1, 1)
	body := trace.Request(req)
	got, err := io.ReadAll(body)
	if string(got) != partial || err != readErr {
		t.Errorf("Read returned %q, %v", got, err)
	}
	if err := body.Close(); err != closeErr {
		t.Errorf("Close returned %v, want %v", err, closeErr)
	}
	if output := trace.req.String(); !strings.Contains(output, "Error reading part data: unexpected EOF") {
		t.Errorf("trace did not report the incomplete part:\n%s", output)
	}
}

func TestMultipartTraceForwardsBytesWithoutBoundary(t *testing.T) {
	const wire = "synthetic multipart body without a boundary"
	req, err := http.NewRequest(http.MethodPost, "http://example.invalid/assets", strings.NewReader(wire))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "multipart/form-data")
	trace := NewTracer(io.Discard).newRoundTripTrace(1, 1)
	body := trace.Request(req)
	got, err := io.ReadAll(body)
	if string(got) != wire || err != nil {
		t.Errorf("Read returned %q, %v", got, err)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	if output := trace.req.String(); !strings.Contains(output, "No boundary found") {
		t.Errorf("trace did not report the missing boundary:\n%s", output)
	}
}

func TestMultipartTraceCloseUnblocksRead(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	source := &observedRequestBody{PipeReader: reader, started: make(chan struct{})}
	req, err := http.NewRequest(http.MethodPost, "http://example.invalid/assets", source)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "multipart/form-data; boundary=test")
	trace := NewTracer(io.Discard).newRoundTripTrace(1, 1)
	body := trace.Request(req)
	readResult := make(chan error, 1)
	go func() {
		_, err := body.Read(make([]byte, 64))
		readResult <- err
	}()
	<-source.started
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-readResult; err != io.ErrClosedPipe {
		t.Errorf("Read returned %v, want %v", err, io.ErrClosedPipe)
	}
	if output := trace.req.String(); !strings.Contains(output, "Body:\n  (empty)\n") {
		t.Errorf("trace did not report the empty body:\n%s", output)
	}
}

type observedRequestBody struct {
	*io.PipeReader
	started chan struct{}
}

func (b *observedRequestBody) Read(p []byte) (int, error) {
	close(b.started)
	return b.PipeReader.Read(p)
}

func BenchmarkMultipartTrace(b *testing.B) {
	for _, sizeMiB := range []int{1, 8} {
		b.Run(fmt.Sprintf("%dMiB", sizeMiB), func(b *testing.B) {
			size := sizeMiB << 20
			b.SetBytes(int64(size))
			b.ReportAllocs()
			for b.Loop() {
				req, written := syntheticMultipartRequest(b, size)
				trace := NewTracer(io.Discard).newRoundTripTrace(1, 1)
				body := trace.Request(req)
				if _, err := io.Copy(io.Discard, body); err != nil {
					b.Fatal(err)
				}
				if err := body.Close(); err != nil {
					b.Fatal(err)
				}
				_ = trace.req.String()
				<-written
			}
		})
	}
}

type bodyWithErrors struct {
	reader   *strings.Reader
	readErr  error
	closeErr error
}

func (b *bodyWithErrors) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	if err == io.EOF {
		return n, b.readErr
	}
	return n, err
}

func (b *bodyWithErrors) Close() error {
	return b.closeErr
}

func syntheticMultipartRequest(t testing.TB, fileSize int) (*http.Request, <-chan []byte) {
	t.Helper()
	reader, writer := io.Pipe()
	wireHash := sha256.New()
	m := multipart.NewWriter(io.MultiWriter(writer, wireHash))
	req, err := http.NewRequest(http.MethodPost, "http://example.invalid/assets", reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", m.FormDataContentType())
	req.Header.Set("X-Api-Key", "abcd-synthetic-key-wxyz")

	written := make(chan []byte, 1)
	go func() {
		err := writeSyntheticMultipart(m, fileSize)
		_ = writer.CloseWithError(err)
		written <- wireHash.Sum(nil)
	}()
	return req, written
}

func writeSyntheticMultipart(m *multipart.Writer, fileSize int) error {
	file, err := m.CreateFormFile("assetData", "synthetic.bin")
	if err != nil {
		return err
	}
	tail := "TAIL-END"
	chunk := bytes.Repeat([]byte{'a'}, 32<<10)
	for remaining := fileSize - len(tail); remaining > 0; {
		n := min(remaining, len(chunk))
		if _, err := file.Write(chunk[:n]); err != nil {
			return err
		}
		remaining -= n
	}
	if _, err := io.WriteString(file, tail); err != nil {
		return err
	}
	if err := m.WriteField("testField", "field-after-file"); err != nil {
		return err
	}
	sidecar, err := m.CreateFormFile("sidecarData", "synthetic.xmp")
	if err != nil {
		return err
	}
	if _, err := io.WriteString(sidecar, "sidecar-preview"); err != nil {
		return err
	}
	return m.Close()
}
