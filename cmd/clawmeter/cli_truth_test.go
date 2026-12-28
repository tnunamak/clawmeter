package main

import (
	"net"
	"strings"
	"testing"
)

func TestCommandsRefuseInputTheyWouldIgnore(t *testing.T) {
	bin := buildBinary(t)
	for _, c := range []struct {
		name, want string
		args       []string
	}{
		{"a provider without its flag", "--provider", []string{"status", "claude"}},
		{"both login switches", "not both", []string{"tray", "--install", "--uninstall"}},
		{"a third word", "Usage: clawmeter config set", []string{"config", "set", "poll_interval", "600", "extra"}},
		{"an interval of years", "one day", []string{"config", "set", "poll_interval", "999999999"}},
		{"yes for a switch", "check_for_updates takes true or false", []string{"config", "set", "check_for_updates", "yes"}},
		{"a word for seconds", "poll_interval takes a whole number of seconds", []string{"config", "set", "poll_interval", "often"}},
		{"a word for percent", "warning_threshold takes a percentage", []string{"config", "set", "warning_threshold", "high"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			stdout, stderr, code := runWithHome(t, bin, t.TempDir(), c.args...)
			if code == 0 || stdout != "" || !strings.Contains(stderr, c.want) {
				t.Fatalf("exit %d, stdout = %q, stderr = %q; want a refusal with %q", code, stdout, stderr, c.want)
			}
		})
	}
}

func TestPollIntervalOfOneDayIsAccepted(t *testing.T) {
	if _, stderr, code := runWithHome(t, buildBinary(t), t.TempDir(), "config", "set", "poll_interval", "86400"); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}

func TestHubDoesNotSayListeningWhenTheAddressIsTaken(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	_, stderr, code := runWithHomeEnv(t, buildBinary(t), t.TempDir(), []string{hubKeyEnv + "=" + validHubKey}, "hub", "--listen", taken.Addr().String())
	if code == 0 || strings.Contains(stderr, "listening on") || !strings.Contains(stderr, "hub server:") {
		t.Fatalf("exit %d, stderr = %q", code, stderr)
	}
}
