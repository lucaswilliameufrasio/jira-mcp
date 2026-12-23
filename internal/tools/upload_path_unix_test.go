//go:build unix

package tools

import (
	"path/filepath"
	"syscall"
	"testing"
)

func TestUploadByPathRefusesFIFOWithoutBlocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe.txt")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("FIFO unavailable: %v", err)
	}
	newUploadFixture(t, filepath.Dir(path)).expectRefusal(t, map[string]any{"path": path}, "arquivo regular")
}
