//go:build !darwin || !cgo

package keychain

func DeepSeek() Wallet { return nil }

func BigModel() Wallet { return nil }

func Gemini() Wallet { return nil }
