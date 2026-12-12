package daemon

import "golang.org/x/sys/windows"

func confirmLocal(text string) bool {
	body, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return false
	}
	title, _ := windows.UTF16PtrFromString("Origin MCP · 本机一次性授权")
	choice, err := windows.MessageBox(0, body, title, 0x4|0x30|0x100|0x10000)
	return err == nil && choice == 6
}
