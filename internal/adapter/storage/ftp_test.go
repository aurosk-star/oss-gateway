package storage

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"path"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFTPNestedObjectLifecycle(t *testing.T) {
	driver, _ := startFTPTestServer(t, make(map[string][]byte), nil)
	checkObjectLifecycle(t, driver)
}

func TestFTPProbeVerifiesReadbackAndCleansUp(t *testing.T) {
	for _, mode := range []string{"round trip", "corrupt readback"} {
		t.Run(mode, func(t *testing.T) {
			files := make(map[string][]byte)
			var readback bool
			driver, stop := startFTPTestServer(t, files, func(value []byte) []byte {
				readback = true
				if mode == "corrupt readback" {
					return []byte("corrupt")
				}
				return value
			})
			err := driver.Probe(t.Context())
			stop()
			if (err != nil) != (mode == "corrupt readback") || !readback || len(files) != 0 {
				t.Fatalf("Probe() = %v, retrieved = %t, remaining objects = %d", err, readback, len(files))
			}
		})
	}
}

func startFTPTestServer(t *testing.T, files map[string][]byte, transform func([]byte) []byte) (Driver, func()) {
	t.Helper()
	server, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		dirs := map[string]bool{".": true}
		for {
			conn, err := server.Accept()
			if err != nil {
				return
			}
			serveFTPTestSession(t, conn, dirs, files, transform)
		}
	}()
	stop := sync.OnceFunc(func() {
		_ = server.Close()
		<-stopped
	})
	t.Cleanup(stop)

	driver, err := NewFTP(Config{Type: "ftp", Endpoint: server.Addr().String(), Username: "user", Password: "pass"})
	if err != nil {
		t.Fatal(err)
	}
	return driver, stop
}

func serveFTPTestSession(t *testing.T, conn net.Conn, dirs map[string]bool, files map[string][]byte, transform func([]byte) []byte) {
	t.Helper()
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	var passive *net.TCPListener
	defer func() {
		if passive != nil {
			_ = passive.Close()
		}
	}()
	reply := func(format string, args ...any) {
		if _, err := fmt.Fprintf(conn, format+"\r\n", args...); err != nil {
			t.Error(err)
		}
	}
	reply("220 FTP test service ready")
	scanner := bufio.NewScanner(conn)
	for scanner.Scan() {
		command, arg, _ := strings.Cut(scanner.Text(), " ")
		switch command {
		case "USER":
			if arg != "user" {
				t.Errorf("unexpected FTP user %q", arg)
			}
			reply("331 Password required")
		case "PASS":
			if arg != "pass" {
				t.Errorf("unexpected FTP password %q", arg)
			}
			reply("230 Logged in")
		case "FEAT":
			reply("502 No extensions")
		case "TYPE":
			reply("200 Transfer mode set")
		case "QUIT":
			reply("221 Goodbye")
			return
		case "MKD":
			if !dirs[path.Dir(arg)] {
				reply("550 No such directory")
				continue
			}
			dirs[arg] = true
			reply("257 Directory created")
		case "EPSV":
			if passive != nil {
				_ = passive.Close()
			}
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Error(err)
				reply("425 Data connection unavailable")
				continue
			}
			passive = listener
			_ = passive.SetDeadline(time.Now().Add(3 * time.Second))
			reply("229 Entering Extended Passive Mode (|||%d|)", passive.Addr().(*net.TCPAddr).Port)
		case "STOR", "RETR":
			value, exists := files[arg]
			if !dirs[path.Dir(arg)] || command == "RETR" && !exists {
				reply("550 No such file")
				continue
			}
			data, err := passive.Accept()
			if err != nil {
				t.Error(err)
				reply("425 Data connection unavailable")
				continue
			}
			_ = data.SetDeadline(time.Now().Add(3 * time.Second))
			reply("150 Opening binary data connection")
			if command == "STOR" {
				files[arg], err = io.ReadAll(data)
			} else {
				if transform != nil {
					value = transform(value)
				}
				_, err = data.Write(value)
			}
			_ = data.Close()
			if err != nil {
				t.Error(err)
				reply("426 Data transfer aborted")
				continue
			}
			reply("226 Data transfer complete")
		case "SIZE", "DELE":
			value, exists := files[arg]
			if !exists {
				reply("550 No such file")
				continue
			}
			if command == "SIZE" {
				reply("213 %d", len(value))
			} else {
				delete(files, arg)
				reply("250 Deleted")
			}
		default:
			t.Errorf("unexpected FTP command %q", command)
			reply("502 Command unavailable")
		}
	}
	if err := scanner.Err(); err != nil {
		t.Error(err)
	}
}
