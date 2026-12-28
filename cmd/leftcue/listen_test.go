package main

import (
	"net"
	"strconv"
	"testing"
)

func TestDashboardListen(t *testing.T) {
	for _, container := range []bool{false, true} {
		ln, host, err := listenDashboard(0, container)
		if err != nil {
			t.Fatal(err)
		}
		_ = ln.Close()
		addr := ln.Addr().(*net.TCPAddr)
		if container != addr.IP.IsUnspecified() || !container && !addr.IP.IsLoopback() {
			t.Fatalf("unexpected listener %v", addr)
		}
		if host != "127.0.0.1:"+strconv.Itoa(addr.Port) {
			t.Fatalf("unexpected browser origin %q", host)
		}
	}
}
