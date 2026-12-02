package sshbridge

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"golang.org/x/crypto/ssh"
	"io"
	"net"
	"testing"
	"time"
)

func TestTransportProbeIsExplicitlyRegisteredAndDoesNotExecute(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "default-denied", true: "registered"}[enabled], func(t *testing.T) {
			_, h, _ := ed25519.GenerateKey(rand.Reader)
			host, _ := ssh.NewSignerFromKey(h)
			_, p, _ := ed25519.GenerateKey(rand.Reader)
			peer, _ := ssh.NewSignerFromKey(p)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			done := make(chan error, 1)
			setupStarted, setupStopped := make(chan struct{}), make(chan struct{})
			go func() {
				c, e := ln.Accept()
				if e != nil {
					done <- e
					return
				}
				c.SetDeadline(time.Now().Add(5 * time.Second))
				if !enabled {
					done <- Serve(c, host, peer.PublicKey(), testHandler{})
					return
				}
				done <- ServeWithTransportProbes(c, host, peer.PublicKey(), testHandler{}, func(probeContext context.Context, extra []byte) (func(io.ReadWriteCloser), bool) {
					if string(extra) == "pending" {
						return func(io.ReadWriteCloser) { close(setupStarted); <-probeContext.Done(); close(setupStopped) }, true
					}
					if string(extra) != "valid" {
						return nil, false
					}
					return func(c io.ReadWriteCloser) { io.Copy(c, c) }, true
				})
			}()
			conn, err := net.Dial("tcp", ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			client, err := Client(conn, "probe", peer, host.PublicKey())
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if ch, _, err := client.OpenChannel("pairshell-transport-probe", []byte("invalid")); err == nil {
				ch.Close()
				t.Fatal("invalid probe accepted")
			}
			ch, reqs, err := client.OpenChannel("pairshell-transport-probe", []byte("valid"))
			if !enabled {
				if err == nil {
					ch.Close()
					t.Fatal("default server accepted probe")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				go ssh.DiscardRequests(reqs)
				if _, err = ch.Write([]byte("test")); err != nil {
					t.Fatal(err)
				}
				got := make([]byte, 4)
				if _, err = io.ReadFull(ch, got); err != nil || string(got) != "test" {
					t.Fatalf("probe echo %q %v", got, err)
				}
				ch.Close()
				pending, requests, err := client.OpenChannel("pairshell-transport-probe", []byte("pending"))
				if err != nil {
					t.Fatal(err)
				}
				defer pending.Close()
				go ssh.DiscardRequests(requests)
				select {
				case <-setupStarted:
				case <-time.After(time.Second):
					t.Fatal("pending setup did not start")
				}
			}
			client.Close()
			if enabled {
				select {
				case <-setupStopped:
				case <-time.After(time.Second):
					t.Fatal("closing SSH did not cancel in-flight setup")
				}
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("server did not stop")
			}
		})
	}
}
