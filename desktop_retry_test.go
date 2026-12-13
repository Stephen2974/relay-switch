package main

import (
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Stephen2974/relay-switch/internal/control"
)

func TestShutdownInterruptsSSHWhileRetryingGateway(t *testing.T) {
	for _, mode := range []string{"no-retry", "retry-occupied", "retry-free"} {
		t.Run(mode, func(t *testing.T) {
			d, held, _ := desktopFixture(t)
			if d.RetryGateway() {
				t.Fatal("expected a listener conflict")
			}
			desktopCall(t, d, "unlock", `{"password":"isolated-fixture-only"}`)

			// Never send a server identification. The probe has registered
			// its lookup cancellation before it writes the client banner.
			ssh, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer ssh.Close()
			if err := ssh.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			body := fmt.Sprintf(`{"host":"127.0.0.1","port":%d}`, ssh.Addr().(*net.TCPAddr).Port)
			probe := make(chan control.Response, 1)
			go func() { probe <- d.Request(t.Context(), "servers/probe", body) }()
			conn, err := ssh.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var banner [4]byte
			if _, err := io.ReadFull(conn, banner[:]); err != nil || string(banner[:]) != "SSH-" {
				t.Fatalf("missing client banner: %v", err)
			}

			retry := make(chan bool, 1)
			if mode != "no-retry" {
				if mode == "retry-free" {
					if err := held.Close(); err != nil {
						t.Fatal(err)
					}
				}
				go func() { retry <- d.RetryGateway() }()
				// Synchronize with the real retry. It holds the listener
				// mutex while waiting for the probe's service mutex.
				deadline := time.Now().Add(3 * time.Second)
				for d.mu.TryLock() {
					d.mu.Unlock()
					if time.Now().After(deadline) {
						t.Fatal("retry did not enter its critical section")
					}
					time.Sleep(time.Millisecond)
				}
			}
			start := time.Now()
			stopped := make(chan struct{})
			go func() { d.shutdown(); close(stopped) }()
			select {
			case <-stopped:
			case <-time.After(2 * time.Second):
				t.Fatal("shutdown waited for an SSH peer while a retry held the listener lock")
			}
			elapsed := time.Since(start)
			r := <-probe
			t.Logf("shutdown=%v probe=%d detail=%v", elapsed, r.Status, r.Data["detail"])
			if r.Status == 200 || !strings.Contains(fmt.Sprint(r.Data["detail"]), "取消") {
				t.Fatal("pending handshake was not cancelled by shutdown")
			}
			if mode != "no-retry" {
				<-retry
			}
			if d.RetryGateway() || d.Request(t.Context(), "state", "{}").Status != 503 {
				t.Fatal("late call could restart a closed desktop")
			}
		})
	}
}
