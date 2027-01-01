// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 James Braid

package proto

import (
	"net"
	"os"
	"reflect"
	"testing"

	"go.podman.io/common/libnetwork/types"
	"golang.org/x/sys/unix"
)

func socketPair(t *testing.T) (*net.UnixConn, *net.UnixConn) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("socketpair: %v", err)
	}
	mk := func(fd int) *net.UnixConn {
		f := os.NewFile(uintptr(fd), "sock")
		c, err := net.FileConn(f)
		if err != nil {
			t.Fatalf("FileConn: %v", err)
		}
		f.Close()
		return c.(*net.UnixConn)
	}
	return mk(fds[0]), mk(fds[1])
}

func TestRequestRoundTripNoFD(t *testing.T) {
	a, b := socketPair(t)
	defer a.Close()
	defer b.Close()
	want := Request{Action: "plugin-setup", ContainerID: "abc", ContainerName: "web", Plugin: &PluginNetwork{Network: "net0", Marker: "netns-test", Options: types.PerNetworkOptions{StaticIPs: []net.IP{net.ParseIP("10.0.0.5")}}}}
	errc := make(chan error, 1)
	go func() { errc <- WriteRequest(a, want, -1) }()
	got, fd, err := ReadRequest(b)
	if err != nil {
		t.Fatalf("ReadRequest: %v", err)
	}
	if werr := <-errc; werr != nil {
		t.Fatalf("WriteRequest: %v", werr)
	}
	if fd != -1 || !reflect.DeepEqual(got, want) {
		t.Fatalf("mismatch fd=%d got=%+v", fd, got)
	}
}

func TestEarlyRejection(t *testing.T) {
	for _, reply := range []Response{{Error: "uid not allowed"}, {OK: true}} {
		client, server := socketPair(t)
		defer client.Close()
		if err := WriteResponse(server, reply); err != nil {
			t.Fatal(err)
		}
		server.Close()
		got, err := exchange(client, Request{}, -1)
		if reply.OK {
			if err == nil || got.OK {
				t.Fatal("accepted success for an unsent request")
			}
		} else if err != nil || got != reply {
			t.Fatalf("got %+v, %v, want %+v", got, err, reply)
		}
	}
}

func TestResponseRoundTrip(t *testing.T) {
	a, b := socketPair(t)
	defer a.Close()
	defer b.Close()
	want := Response{OK: false, Error: "boom"}
	errc := make(chan error, 1)
	go func() { errc <- WriteResponse(a, want) }()
	got, err := ReadResponse(b)
	if err != nil {
		t.Fatalf("ReadResponse: %v", err)
	}
	if werr := <-errc; werr != nil {
		t.Fatalf("WriteResponse: %v", werr)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mismatch got=%+v", got)
	}
}
