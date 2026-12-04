package main

import (
	"bytes"
	"testing"
)

func TestStatuslineSetupPreservesLargeUnrelatedJSONNumbers(t *testing.T) {
	input := []byte(`{"existing":{"counter":9007199254740993}}`)
	output, changed, err := mergeClaudeStatusLine(input, false)
	if err != nil || !changed {
		t.Fatalf("merge failed: changed=%v err=%v", changed, err)
	}
	if !bytes.Contains(output, []byte("9007199254740993")) {
		t.Fatal("statusline setup changed a number in unrelated settings")
	}
}
