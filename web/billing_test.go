package web

import (
	"bytes"
	"context"
	"testing"
)

func TestBillingInputAndResult(t *testing.T) {
	for _, pair := range [][2]string{{"gemini", "connect"}, {"deepseek", "connect"}, {"bigmodel", "connect"}, {"https://example.invalid/", "connect"}, {"grok", "open"}, {"", "refresh"}} {
		if _, err := ReadBilling(context.Background(), pair[0], pair[1]); err == nil {
			t.Fatal("unexpected reader")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ReadBilling(ctx, "chatgpt", "connect"); err == nil {
		t.Fatal("canceled")
	}
	if _, err := result([]byte(`"login_required"`), "refresh"); err == nil || err.Error() != "login_required" {
		t.Fatal(err)
	}
	if _, err := result([]byte(`"login_timeout"`), "connect"); err == nil || err.Error() != "login_timeout" {
		t.Fatal(err)
	}
	for _, v := range [][]byte{nil, []byte("null"), []byte("[]"), []byte("{}{}"), bytes.Repeat([]byte("ab"), 3000)} {
		if _, err := result(v, "connect"); err == nil {
			t.Fatal("unexpected payload")
		}
	}
	if _, err := result([]byte("{}\n"), "clear"); err != nil {
		t.Fatal(err)
	}
	if _, err := result([]byte(`{"source":"play"}`), "clear"); err == nil {
		t.Fatal("unexpected result when clearing")
	}
	if _, err := result([]byte(`{"source":"play"}`), "connect"); err != nil {
		t.Fatal(err)
	}
	// The reader and plan bundle are not served by the HTTP file system.
	if assets, err := Assets(); err == nil {
		if _, err := assets.Open("billing/Reader"); err == nil {
			t.Fatal("reader served as a public asset")
		}
	}
}
