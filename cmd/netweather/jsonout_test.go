package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestJSONOutEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("empty slices and maps", func(t *testing.T) {
		t.Parallel()
		type Nested struct {
			EmptySlice []string          `json:"empty_slice"`
			NilSlice   []string          `json:"nil_slice"`
			EmptyMap   map[string]string `json:"empty_map"`
			NilMap     map[string]string `json:"nil_map"`
		}

		var buf bytes.Buffer
		data := Nested{
			EmptySlice: []string{},
			NilSlice:   nil,
			EmptyMap:   map[string]string{},
			NilMap:     nil,
		}

		if err := writeJSON(&buf, data); err != nil {
			t.Fatalf("writeJSON: %v", err)
		}

		var env cliEnvelope
		if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v (output: %q)", err, buf.String())
		}

		m, ok := env.Data.(map[string]any)
		if !ok {
			t.Fatalf("expected map in Data, got %T", env.Data)
		}

		// Check empty slice vs nil slice/map serialization
		if m["empty_slice"] == nil {
			t.Fatal("expected empty_slice to be non-nil ([]), got nil")
		}
		if m["nil_slice"] != nil {
			t.Fatalf("expected nil_slice to be nil (null), got %v", m["nil_slice"])
		}
		if m["empty_map"] == nil {
			t.Fatal("expected empty_map to be non-nil ({}), got nil")
		}
		if m["nil_map"] != nil {
			t.Fatalf("expected nil_map to be nil (null), got %v", m["nil_map"])
		}
	})

	t.Run("nested structs and maps", func(t *testing.T) {
		t.Parallel()
		type Inner struct {
			Value string `json:"value"`
		}
		type Outer struct {
			Inner  Inner          `json:"inner"`
			SubMap map[string]any `json:"sub_map"`
		}

		var buf bytes.Buffer
		data := Outer{
			Inner: Inner{Value: "nested-val"},
			SubMap: map[string]any{
				"key": 123,
			},
		}

		if err := writeJSON(&buf, data); err != nil {
			t.Fatalf("writeJSON: %v", err)
		}

		var env cliEnvelope
		if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}

		m, ok := env.Data.(map[string]any)
		if !ok {
			t.Fatalf("expected map, got %T", env.Data)
		}

		innerMap, ok := m["inner"].(map[string]any)
		if !ok {
			t.Fatalf("expected inner map, got %T", m["inner"])
		}
		if innerMap["value"] != "nested-val" {
			t.Fatalf("expected nested-val, got %v", innerMap["value"])
		}

		subMap, ok := m["sub_map"].(map[string]any)
		if !ok {
			t.Fatalf("expected sub_map map, got %T", m["sub_map"])
		}
		// json.Unmarshal decodes numbers as float64 by default into any
		if subMap["key"] != float64(123) {
			t.Fatalf("expected 123, got %v", subMap["key"])
		}
	})

	t.Run("writer error propagation", func(t *testing.T) {
		t.Parallel()

		failingWriter := &errWriter{err: errors.New("disk full")}

		err := writeJSON(failingWriter, "some data")
		if err == nil {
			t.Fatal("expected error from writeJSON with failing writer, got nil")
		}
		if !strings.Contains(err.Error(), "disk full") && !strings.Contains(err.Error(), "write json") {
			t.Fatalf("unexpected error wrapping: %v", err)
		}

		errErr := writeJSONError(failingWriter, "ERR_CODE", errors.New("boom"))
		if errErr == nil {
			t.Fatal("expected error from writeJSONError with failing writer, got nil")
		}
	})

	t.Run("trailing newline behavior", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		if err := writeJSON(&buf, "test-data"); err != nil {
			t.Fatalf("writeJSON: %v", err)
		}

		raw := buf.Bytes()
		if len(raw) == 0 {
			t.Fatal("output is empty")
		}
		if raw[len(raw)-1] != '\n' {
			t.Fatalf("expected trailing newline '\\n', got %q", raw[len(raw)-1])
		}

		// Also check error helper trailing newline
		var bufErr bytes.Buffer
		if err := writeJSONError(&bufErr, "ERR", errors.New("fail")); err != nil {
			t.Fatalf("writeJSONError: %v", err)
		}
		rawErr := bufErr.Bytes()
		if len(rawErr) == 0 {
			t.Fatal("error output is empty")
		}
		if rawErr[len(rawErr)-1] != '\n' {
			t.Fatalf("expected trailing newline '\\n' on error output, got %q", rawErr[len(rawErr)-1])
		}
	})

	t.Run("indentation behavior", func(t *testing.T) {
		t.Parallel()

		// json.NewEncoder by default produces compact JSON without custom indentation (single line per record before newline)
		var buf bytes.Buffer
		if err := writeJSON(&buf, map[string]string{"a": "1", "b": "2"}); err != nil {
			t.Fatalf("writeJSON: %v", err)
		}

		output := buf.String()
		// Should not contain internal newlines (only the trailing newline at the very end)
		trimmed := strings.TrimSuffix(output, "\n")
		if strings.Contains(trimmed, "\n") {
			t.Fatalf("expected compact single-line JSON without internal indentation newlines, got: %q", output)
		}
	})
}

type errWriter struct {
	err error
}

func (e *errWriter) Write(p []byte) (int, error) {
	return 0, e.err
}
