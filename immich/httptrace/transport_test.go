package httptrace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestDecoratedMultipartRoundTrip(t *testing.T) {
	var responseWire bytes.Buffer
	responseForm := multipart.NewWriter(&responseWire)
	largeField := "field-start-" + strings.Repeat("x", 32<<10) + "-field-end"
	if err := responseForm.WriteField("responseField", largeField); err != nil {
		t.Fatal(err)
	}
	part, err := responseForm.CreateFormFile("responseFile", "response.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, strings.Repeat("y", 2040)+"RESP-END"); err != nil {
		t.Fatal(err)
	}
	if err := responseForm.Close(); err != nil {
		t.Fatal(err)
	}

	req, requestHash := syntheticMultipartRequest(t, 96<<10)
	var requestBodyHash []byte
	output := &traceCapture{complete: make(chan string, 1)}
	client := &http.Client{Transport: NewTracer(output).DecorateRT(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		hash := sha256.New()
		if _, err := io.Copy(hash, r.Body); err != nil {
			return nil, err
		}
		requestBodyHash = hash.Sum(nil)
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header: http.Header{
				"Content-Type": {responseForm.FormDataContentType()},
				"X-Api-Key":    {"tiny-key"},
			},
			Body: io.NopCloser(bytes.NewReader(responseWire.Bytes())),
		}, nil
	}))}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	received, readErr := io.ReadAll(resp.Body)
	closeErr := resp.Body.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(requestBodyHash, <-requestHash) {
		t.Error("decorator changed request body bytes")
	}
	if !bytes.Equal(received, responseWire.Bytes()) {
		t.Error("decorator changed response body bytes")
	}
	trace := output.wait(t)
	for _, want := range []string{
		"X-Api-Key: abcd***wxyz", "X-Api-Key: ****",
		"field-after-file", "... (97280 more bytes)",
		largeField, "filename=\"response.bin\"", "... (1024 more bytes)",
	} {
		if !strings.Contains(trace, want) {
			t.Errorf("trace is missing expected content (%d bytes): %.64q", len(want), want)
		}
	}
	for _, unwanted := range []string{"abcd-synthetic-key-wxyz", "tiny-key", "TAIL-END", "RESP-END"} {
		if strings.Contains(trace, unwanted) {
			t.Errorf("trace included %q", unwanted)
		}
	}
}

func TestDecoratedMultipartRoundTripCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const partial = "--test\r\nContent-Disposition: form-data; filename=\"cancel.bin\"\r\n\r\npartial"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.invalid/assets", strings.NewReader(partial))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "multipart/form-data; boundary=test")

	output := &traceCapture{complete: make(chan string, 1)}
	started := make(chan struct{})
	client := &http.Client{Transport: NewTracer(output).DecorateRT(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		buf := make([]byte, len(partial))
		_, readErr := io.ReadFull(r.Body, buf)
		close(started)
		<-r.Context().Done()
		// RoundTripper may close the request body after returning.
		go r.Body.Close()
		return nil, errors.Join(readErr, r.Context().Err())
	}))}

	finished := make(chan error, 1)
	go func() {
		_, err := client.Do(req)
		finished <- err
	}()
	select {
	case <-started:
		cancel()
	case <-time.After(5 * time.Second):
		t.Fatal("transport did not read the partial multipart request")
	}

	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("client returned %v, want context cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("client did not return after cancellation")
	}

	trace := output.wait(t)
	for _, want := range []string{"filename=\"cancel.bin\"", "Error reading part data: unexpected EOF", "Error: context canceled"} {
		if !strings.Contains(trace, want) {
			t.Errorf("canceled trace is missing %q", want)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type traceCapture struct {
	out      bytes.Buffer
	complete chan string
}

func (c *traceCapture) Write(p []byte) (int, error) {
	n, err := c.out.Write(p)
	if bytes.HasPrefix(p, []byte("\\---- client #")) {
		c.complete <- c.out.String()
	}
	return n, err
}

func (c *traceCapture) wait(t *testing.T) string {
	t.Helper()
	select {
	case trace := <-c.complete:
		return trace
	case <-time.After(5 * time.Second):
		t.Fatal("tracer did not write the round trip")
		return ""
	}
}
