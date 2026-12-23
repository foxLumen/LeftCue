//go:build !darwin || !cgo

package collect

const CursorCanAuthorize = false

func cursorSystemLogin(bool) string { return "" }
