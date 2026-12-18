//go:build windows

package aimode

import (
	"fmt"
	"syscall"
	"time"
)

var (
	user32DLL        = syscall.NewLazyDLL("user32.dll")
	setCursorPosProc = user32DLL.NewProc("SetCursorPos")
	mouseEventProc   = user32DLL.NewProc("mouse_event")
)

const (
	mouseEventLeftDown = 0x0002
	mouseEventLeftUp   = 0x0004
)

// clickAt sends a real desktop mouse click. Chrome only raises its native file
// chooser for trusted input, which a DevTools Input.dispatchMouseEvent is not.
func clickAt(x, y int) error {
	if result, _, callErr := setCursorPosProc.Call(uintptr(x), uintptr(y)); result == 0 {
		return fmt.Errorf("SetCursorPos: %v", callErr)
	}
	time.Sleep(60 * time.Millisecond)
	mouseEventProc.Call(mouseEventLeftDown, 0, 0, 0, 0)
	time.Sleep(60 * time.Millisecond)
	mouseEventProc.Call(mouseEventLeftUp, 0, 0, 0, 0)
	return nil
}
