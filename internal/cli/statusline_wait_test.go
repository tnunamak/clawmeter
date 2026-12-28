package cli

import (
	"io"
	"testing"
	"time"
)

func TestStatuslineInputWithin(t *testing.T) {
	reader, writer := io.Pipe()
	go func() {
		for _, piece := range []string{`{"rate`, `_limits":`, `{}}`} {
			_, _ = writer.Write([]byte(piece))
		}
		_ = writer.Close()
	}()
	if got := string(ReadStatuslineInputWithin(reader, time.Minute)); got != `{"rate_limits":{}}` {
		t.Fatalf("payload in pieces: %q", got)
	}
	silent, hold := io.Pipe()
	defer hold.Close()
	if got := ReadStatuslineInputWithin(silent, time.Millisecond); got != nil {
		t.Fatalf("silent pipe gave %q", got)
	}
	held, holder := io.Pipe()
	defer holder.Close()
	go func() { _, _ = holder.Write([]byte(`{"rate_limits":{}}`)) }()
	if got := string(ReadStatuslineInputWithin(held, time.Second)); got != `{"rate_limits":{}}` {
		t.Fatalf("payload on a pipe that stays open: %q", got)
	}
	large, writer := io.Pipe()
	defer writer.Close()
	go func() { _, _ = writer.Write(make([]byte, MaxStatuslineInput+1)) }()
	if got := ReadStatuslineInputWithin(large, time.Minute); got != nil {
		t.Fatalf("too large a payload gave %d bytes", len(got))
	}
	if ReadStatuslineInputWithin(nil, time.Minute) != nil {
		t.Fatal("no input must give nothing")
	}
}
