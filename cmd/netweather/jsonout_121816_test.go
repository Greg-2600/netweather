package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestJSONOutEncodingAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("writeJSON success", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		data := map[string]string{"status": "ok", "foo": "bar"}
		if err := writeJSON(&buf, data); err != nil {
			t.Fatalf("writeJSON: %v", err)
		}

		var env cliEnvelope
		if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v (output: %q)", err, buf.String())
		}
		if env.Error != nil {
			t.Fatalf("unexpected error envelope: %+v", env.Error)
		}

		m, ok := env.Data.(map[string]any)
		if !ok {
			t.Fatalf("env.Data is not a map: %T", env.Data)
		}
		if m["status"] != "ok" || m["foo"] != "bar" {
			t.Fatalf("unexpected data: %+v", m)
		}
	})

	t.Run("writeJSONError with error", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		testErr := errors.New("something went wrong")
		if err := writeJSONError(&buf, "ERR_CODE", testErr); err != nil {
			t.Fatalf("writeJSONError: %v", err)
		}

		var env cliEnvelope
		if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v (output: %q)", err, buf.String())
		}
		if env.Data != nil {
			t.Fatalf("unexpected data envelope: %+v", env.Data)
		}
		if env.Error == nil {
			t.Fatal("expected error envelope, got nil")
		}
		if env.Error.Code != "ERR_CODE" {
			t.Fatalf("error code = %q, want %q", env.Error.Code, "ERR_CODE")
		}
		if env.Error.Message != "something went wrong" {
			t.Fatalf("error message = %q, want %q", env.Error.Message, "something went wrong")
		}
	})

	t.Run("writeJSONError with nil error", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		if err := writeJSONError(&buf, "ERR_NIL", nil); err != nil {
			t.Fatalf("writeJSONError: %v", err)
		}

		var env cliEnvelope
		if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v (output: %q)", err, buf.String())
		}
		if env.Error == nil {
			t.Fatal("expected error envelope, got nil")
		}
		if env.Error.Code != "ERR_NIL" {
			t.Fatalf("error code = %q, want %q", env.Error.Code, "ERR_NIL")
		}
		if env.Error.Message != "unknown error" {
			t.Fatalf("error message = %q, want %q", env.Error.Message, "unknown error")
		}
	})

	t.Run("writeEnvelope encoder error", func(t *testing.T) {
		t.Parallel()
		// unencodable data for json encoder (e.g. channel or function)
		err := writeJSON(&bufWithWriterError{}, make(chan int))
		if err == nil {
			t.Fatal("expected error encoding channel, got nil")
		}
	})
}

type bufWithWriterError struct{}

func (b *bufWithWriterError) Write(p []byte) (int, error) {
	return 0, errors.New("write failed")
}
