// Command ptcheck checks a lyrebird transport end to end without tor: it
// starts lyrebird as tor would (managed client mode), connects through the
// transport's SOCKS5 listener to a bridge given as a torrc Bridge line, and
// does the TLS handshake that starts Tor's link protocol with the bridge.
// A completed handshake means the transport carried data both ways.
//
//	ptcheck -lyrebird ./lyrebird -state /tmp/pt-state \
//		-bridge 'snowflake 192.0.2.3:80 2B28... fingerprint=2B28... url=... ice=...'
//
// Build it like lyrebird:
//
//	GOARCH=amd64 airos/build.sh /tmp/ptcheck ./airos/ptcheck
package main

import (
	"bufio"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"
)

func main() {
	lyrebird := flag.String("lyrebird", "./lyrebird", "lyrebird binary")
	state := flag.String("state", "", "TOR_PT_STATE_LOCATION (required)")
	bridge := flag.String("bridge", "", "bridge line: TRANSPORT HOST:PORT [FINGERPRINT] [K=V ...]")
	timeout := flag.Duration("timeout", 2*time.Minute, "time limit for the connection and handshake")
	logLevel := flag.String("loglevel", "INFO", "lyrebird -logLevel (its log is in STATE/lyrebird.log)")
	flag.Parse()
	if *state == "" || *bridge == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*lyrebird, *state, *bridge, *logLevel, *timeout); err != nil {
		fmt.Printf("FAIL %v\n", err)
		os.Exit(1)
	}
}

func run(lyrebird, state, bridge, logLevel string, timeout time.Duration) error {
	fields := strings.Fields(bridge)
	if len(fields) < 2 {
		return errors.New("bridge line needs at least a transport and an address")
	}
	transport, target := fields[0], fields[1]
	var args []string
	for _, f := range fields[2:] {
		if strings.Contains(f, "=") {
			args = append(args, escapeArg(f))
		}
	}

	cmd := exec.Command(lyrebird, "-enableLogging", "-logLevel", logLevel)
	cmd.Env = append(os.Environ(),
		"TOR_PT_MANAGED_TRANSPORT_VER=1",
		"TOR_PT_CLIENT_TRANSPORTS="+transport,
		"TOR_PT_STATE_LOCATION="+state,
		"TOR_PT_EXIT_ON_STDIN_CLOSE=1",
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		stdin.Close()
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
			<-done
		}
	}()

	socksAddr := ""
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		line := sc.Text()
		fmt.Printf("     lyrebird: %s\n", line)
		f := strings.Fields(line)
		if len(f) >= 4 && f[0] == "CMETHOD" && f[1] == transport && f[2] == "socks5" {
			socksAddr = f[3]
		}
		if strings.HasPrefix(line, "CMETHOD-ERROR") || strings.HasPrefix(line, "ENV-ERROR") {
			return errors.New(line)
		}
		if line == "CMETHODS DONE" {
			break
		}
	}
	if socksAddr == "" {
		return fmt.Errorf("lyrebird offered no socks5 listener for %s", transport)
	}
	go io.Copy(io.Discard, stdout)

	start := time.Now()
	deadline := start.Add(timeout)
	conn, err := net.DialTimeout("tcp", socksAddr, 10*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(deadline)
	if err := socks5Connect(conn, strings.Join(args, ";"), target); err != nil {
		return fmt.Errorf("socks: %w", err)
	}
	fmt.Printf("     socks connect to %s through %s took %v\n", target, transport, time.Since(start).Round(time.Millisecond))

	// Tor bridges present a self-signed link certificate; tor checks the
	// identity in its own protocol, not through the TLS certificate.
	tc := tls.Client(conn, &tls.Config{InsecureSkipVerify: true, ServerName: "www.example.com"})
	if err := tc.Handshake(); err != nil {
		return fmt.Errorf("TLS handshake with the bridge: %w", err)
	}
	cs := tc.ConnectionState()
	subject := ""
	if len(cs.PeerCertificates) > 0 {
		subject = cs.PeerCertificates[0].Subject.String()
	}
	fmt.Printf("ok   %s: TLS %s with the bridge after %v, certificate %q\n", transport,
		tls.VersionName(cs.Version), time.Since(start).Round(time.Millisecond), subject)
	return nil
}

// escapeArg escapes a K=V pair for the SOCKS arguments of the
// pluggable-transport specification: backslash before ';' and '\' (in the
// value; the key has neither).
func escapeArg(kv string) string {
	k, v, _ := strings.Cut(kv, "=")
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, ";", `\;`)
	return k + "=" + v
}

// socks5Connect does a SOCKS5 CONNECT with username/password
// authentication, which carries the transport arguments: the first 255
// bytes in the username, the rest in the password (a NUL byte if none).
func socks5Connect(c net.Conn, args, target string) error {
	if len(args) > 255*2 {
		return errors.New("bridge arguments longer than 510 bytes")
	}
	user, pass := args, "\x00"
	if len(args) > 255 {
		user, pass = args[:255], args[255:]
	}
	method := byte(0x00)
	if args != "" {
		method = 0x02
	}
	if _, err := c.Write([]byte{5, 1, method}); err != nil {
		return err
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(c, reply); err != nil {
		return err
	}
	if reply[0] != 5 || reply[1] != method {
		return fmt.Errorf("server chose method %d", reply[1])
	}
	if method == 0x02 {
		msg := []byte{1, byte(len(user))}
		msg = append(msg, user...)
		msg = append(msg, byte(len(pass)))
		msg = append(msg, pass...)
		if _, err := c.Write(msg); err != nil {
			return err
		}
		if _, err := io.ReadFull(c, reply); err != nil {
			return err
		}
		if reply[1] != 0 {
			return errors.New("arguments rejected")
		}
	}
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return err
	}
	var port uint16
	if _, err := fmt.Sscanf(portStr, "%d", &port); err != nil {
		return err
	}
	req := []byte{5, 1, 0}
	if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
		req = append(req, 1)
		req = append(req, ip.To4()...)
	} else if ip != nil {
		req = append(req, 4)
		req = append(req, ip.To16()...)
	} else {
		req = append(req, 3, byte(len(host)))
		req = append(req, host...)
	}
	req = binary.BigEndian.AppendUint16(req, port)
	if _, err := c.Write(req); err != nil {
		return err
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(c, head); err != nil {
		return err
	}
	if head[1] != 0 {
		return fmt.Errorf("CONNECT failed with SOCKS reply %d", head[1])
	}
	var skip int
	switch head[3] {
	case 1:
		skip = 4
	case 4:
		skip = 16
	case 3:
		l := make([]byte, 1)
		if _, err := io.ReadFull(c, l); err != nil {
			return err
		}
		skip = int(l[0])
	}
	_, err = io.ReadFull(c, make([]byte, skip+2))
	return err
}
