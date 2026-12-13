package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

const statuslineChainPrefix = clawmeterStatuslineCommand + " --chain="
const maxPriorStatuslineCommand = 8 << 10

func decodeStatuslineChain(encoded string) (string, bool) {
	if len(encoded) > base64.RawURLEncoding.EncodedLen(maxPriorStatuslineCommand) {
		return "", false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	text := string(decoded)
	return text, err == nil && validPriorStatuslineCommand(text)
}

func validPriorStatuslineCommand(command string) bool {
	return len(command) <= maxPriorStatuslineCommand && utf8.ValidString(command) &&
		strings.TrimSpace(command) != "" && !strings.ContainsRune(command, 0)
}

func isInstalledClaudeStatusline(command string) bool {
	if command == clawmeterStatuslineCommand || command == clawmeterStatuslineCommand+" --all" {
		return true
	}
	encoded, chained := strings.CutPrefix(command, statuslineChainPrefix)
	if !chained {
		return false
	}
	_, ok := decodeStatuslineChain(encoded)
	return ok
}

// The previous command was already configured by the operator. It is not
// executed by setup; the user's normal hook runs it with the same stdin.
// Untrusted stdin is never evaluated by the shell.
func runPriorStatusline(command string, input []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd.exe", "/D", "/S", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "/bin/sh", "-c", command)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input), os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		// Command text can contain private parameters. Do not log it.
		fmt.Fprintln(os.Stderr, "clawmeter: previous statusline command did not finish successfully")
	}
}
