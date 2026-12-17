package android

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// Shell runs commands on an inspected device, as root when the device
// needs su for it.
type Shell struct{ Source Source }

func (s Shell) wrap(command string) string {
	if s.Source.UseSU {
		// LDPlayer's su can allocate a PTY even for adb exec-out; its ONLCR
		// processing turns LF into CRLF in binary output (as the importer's
		// live source notes).
		return "su -c " + ShellQuote("stty -onlcr 2>/dev/null; "+command)
	}
	return command
}

// Run returns the standard output of a shell command.
func (s Shell) Run(ctx context.Context, command string) (string, error) {
	var out bytes.Buffer
	if err := s.Read(ctx, command, &out); err != nil {
		return out.String(), err
	}
	return out.String(), nil
}

// Read streams the raw standard output of a shell command (exec-out keeps
// binary data intact). Commands must silence their own diagnostics: Android
// shells may mix them into the stream.
func (s Shell) Read(ctx context.Context, command string, w io.Writer) error {
	cmd := exec.CommandContext(ctx, "adb", "-s", s.Source.Serial, "exec-out", s.wrap(command))
	hideWindow(cmd)
	var stderr bytes.Buffer
	cmd.Stdout = w
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w %s", strings.Fields(command)[0], err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
