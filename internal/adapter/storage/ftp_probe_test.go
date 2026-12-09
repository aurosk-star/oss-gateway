package storage

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestFTPProbeHonorsCancellationWhileWaitingForGreeting(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan struct{})
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			defer conn.Close()
			close(accepted)
			<-stop
		}
	}()
	driver, err := NewFTP(Config{Type: "ftp", Endpoint: listener.Addr().String(), Username: "test", Password: "test"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- driver.Probe(ctx) }()
	select {
	case <-accepted:
	case <-time.After(time.Second):
		t.Fatal("probe did not connect")
	}
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("canceled probe reported success")
		}
	case <-time.After(time.Second):
		t.Fatal("canceled probe remained blocked on the FTP greeting")
	}
}
