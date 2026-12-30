package tmux

import (
	"strings"
	"testing"
)

func TestCaptureEnd_IsNotInTheCommand(t *testing.T) {
	format, text := captureEnd()
	if strings.Contains(format, text) || strings.ReplaceAll(format, "##", "#") != text {
		t.Errorf("format %q, text %q", format, text)
	}
	if again, _ := captureEnd(); again == format {
		t.Error("two captures have the same end")
	}
}
