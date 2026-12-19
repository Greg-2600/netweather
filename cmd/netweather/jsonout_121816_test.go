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

	t.Run("empty slice vs nil", func(t *testing.T) {
		t.Parallel()

		type sliceHolder struct {
			Empty []string `json:"empty"`
			Nil   []string `json:"nil"`
		}

		var bufEmpty bytes.Buffer
		if err := writeJSON(&bufEmpty, sliceHolder{Empty: []string{}, Nil: nil}); err != nil {
			t.Fatalf("writeJSON empty: %v", err)
		}

		// omitempty is NOT on Empty/Nil fields of sliceHolder, but let's check how json encoder handles empty slice vs nil slice,
		// or test with explicit slices / empty slices / nil slices in Data.
		var bufNil bytes.Buffer
		if err := writeJSON(&bufNil, map[string]any{"empty": []string{}, "nil": ([]string)(nil)}); err != nil {
			t.Fatalf("writeJSON nil slice: %v", err)
		}

		var env cliEnvelope
		if err := json.Unmarshal(bufNil.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		m, ok := env.Data.(map[string]any)
		if !ok {
			t.Fatalf("not a map: %T", env.Data)
		}
		if m["empty"] == nil {
			t.Fatal("expected empty slice to be encoded as non-nil (e.g. []), got nil")
		}
		// In standard encoding/json, nil slice marshals to JSON null, empty slice marshals to []
		if m["nil"] != nil {
			t.Fatalf("expected nil slice to marshal to nil (JSON null), got %v", m["nil"])
		}
	})

	t.Run("unicode encoding", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		msg := "Hello, 世界 🌍 Café"
		if err := writeJSON(&buf, map[string]string{"msg": msg}); err != nil {
			t.Fatalf("writeJSON unicode: %v", err)
		}

		var env cliEnvelope
		if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		m, ok := env.Data.(map[string]any)
		if !ok {
			t.Fatalf("not a map: %T", env.Data)
		}
		if m["msg"] != msg {
			t.Fatalf("unicode string corrupted: got %q, want %q", m["msg"], msg)
		}
	})

	t.Run("HTML escaping disabled", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		rawHTML := "<script>alert('xss')</script> & foo"
		if err := writeJSON(&buf, map[string]string{"html": rawHTML}); err != nil {
			t.Fatalf("writeJSON HTML: %v", err)
		}

		// Verify SetEscapeHTML(false) keeps angle brackets unescaped in the raw JSON output
		jsonStr := buf.String()
		if !bytes.Contains(buf.Bytes(), []byte("<script>")) {
			t.Fatalf("expected HTML tags to remain unescaped, got: %s", jsonStr)
		}

		var env cliEnvelope
		if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		m, ok := env.Data.(map[string]any)
		if !ok {
			t.Fatalf("not a map: %T", env.Data)
		}
		if m["html"] != rawHTML {
			t.Fatalf("HTML string mismatch: got %q, want %q", m["html"], rawHTML)
		}
	})

	t.Run("write errors from failing writer", func(t *testing.T) {
		t.Parallel()
		err := writeJSON(&bufWithWriterError{}, "some data")
		if err == nil {
			t.Fatal("expected error from failing writer, got nil")
		}
		errErr := writeJSONError(&bufWithWriterError{}, "CODE", errors.New("fail"))
		if errErr == nil {
			t.Fatal("expected error from failing writer on writeJSONError, got nil")
		}
	})
}

type bufWithWriterError struct{}

func (b *bufWithWriterError) Write(p []byte) (int, error) {
	return 0, errors.New("write failed")
}
