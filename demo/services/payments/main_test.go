package main

import (
	"bytes"
	"testing"
)

// A gzipped leak has to need decompression, or finding it proves nothing.
func TestLogLineIsReallyCompressed(t *testing.T) {
	for _, value := range []string{"999051816000", "999069849989", "046 454 286"} {
		if body := ndjson(map[string]any{"account": value}); bytes.Contains(body, []byte(value)) {
			t.Errorf("%q can be read without decompressing", value)
		}
	}
}
