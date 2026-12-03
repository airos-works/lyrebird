// Command icecheck checks the parts of the system snowflake depends on, on
// the machine it runs on (air/OS / Haiku): interface enumeration through
// github.com/wlynxg/anet and pion's stdnet, a STUN binding over UDP, ICE
// candidate gathering with the settings the snowflake client uses, and a
// WebRTC data channel (ICE, DTLS, SCTP) between two local peers.
//
// Build it like lyrebird:
//
//	GOARCH=amd64 airos/build.sh /tmp/icecheck ./airos/icecheck
//
// It exits non-zero if a check fails. -stun "" skips the network checks.
package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/stun/v3"
	"github.com/pion/transport/v4/stdnet"
	"github.com/pion/webrtc/v4"
	"github.com/wlynxg/anet"
)

func main() {
	stunServer := flag.String("stun", "stun.l.google.com:19302", "STUN server (host:port) for the binding and srflx checks; empty to skip")
	timeout := flag.Duration("timeout", 20*time.Second, "time limit of each network check")
	flag.Parse()

	failed := false
	check := func(name string, err error) {
		if err != nil {
			failed = true
			fmt.Printf("FAIL %s: %v\n", name, err)
		} else {
			fmt.Printf("ok   %s\n", name)
		}
	}

	check("interfaces", checkInterfaces())
	check("stdnet", checkStdnet())
	if *stunServer != "" {
		check("stun binding", checkSTUN(*stunServer, *timeout))
		check("ice gathering (snowflake settings)", checkGathering(*stunServer, *timeout))
	}
	check("data channel between two local peers", checkDataChannel(*timeout))

	if failed {
		os.Exit(1)
	}
}

func checkInterfaces() error {
	ifs, err := anet.Interfaces()
	if err != nil {
		return err
	}
	if len(ifs) == 0 {
		return errors.New("no interfaces")
	}
	nonLoopback := 0
	for i := range ifs {
		addrs, err := anet.InterfaceAddrsByInterface(&ifs[i])
		if err != nil {
			return fmt.Errorf("%s: %w", ifs[i].Name, err)
		}
		var as []string
		for _, a := range addrs {
			as = append(as, a.String())
		}
		fmt.Printf("     %d %-12s mtu %-5d %-17s %-40s %s\n", ifs[i].Index, ifs[i].Name, ifs[i].MTU,
			ifs[i].HardwareAddr, ifs[i].Flags, strings.Join(as, " "))
		if ifs[i].Flags&net.FlagLoopback == 0 && ifs[i].Flags&net.FlagUp != 0 && len(addrs) > 0 {
			nonLoopback++
		}
	}
	if nonLoopback == 0 {
		return errors.New("no interface that is up, not loopback and has an address")
	}
	return nil
}

func checkStdnet() error {
	n, err := stdnet.NewNet()
	if err != nil {
		return err
	}
	ifs, _ := n.Interfaces()
	addrs := 0
	for _, ifc := range ifs {
		a, _ := ifc.Addrs()
		addrs += len(a)
	}
	fmt.Printf("     pion sees %d interfaces, %d addresses\n", len(ifs), addrs)
	if addrs == 0 {
		return errors.New("pion sees no addresses")
	}
	return nil
}

func checkSTUN(server string, timeout time.Duration) error {
	conn, err := net.Dial("udp4", server)
	if err != nil {
		return err
	}
	c, err := stun.NewClient(conn)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	done := make(chan error, 1)
	go func() {
		done <- c.Do(stun.MustBuild(stun.TransactionID, stun.BindingRequest), func(ev stun.Event) {
			if ev.Error != nil {
				done <- ev.Error
				return
			}
			var xor stun.XORMappedAddress
			if err := xor.GetFrom(ev.Message); err != nil {
				done <- err
				return
			}
			fmt.Printf("     local %s, mapped %s\n", conn.LocalAddr(), xor)
			done <- nil
		})
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(timeout):
		return errors.New("timeout")
	}
}

// newAPI makes a webrtc API with the settings the snowflake client uses
// (client/lib/webrtc.go): mDNS off, no loopback candidates, pion's stdnet.
func newAPI(loopback bool) (*webrtc.API, error) {
	s := webrtc.SettingEngine{}
	if !loopback {
		s.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	}
	s.SetIncludeLoopbackCandidate(loopback)
	n, err := stdnet.NewNet()
	if err != nil {
		return nil, err
	}
	s.SetNet(n)
	return webrtc.NewAPI(webrtc.WithSettingEngine(s)), nil
}

func checkGathering(server string, timeout time.Duration) error {
	api, err := newAPI(false)
	if err != nil {
		return err
	}
	pc, err := api.NewPeerConnection(webrtc.Configuration{
		ICEServers: []webrtc.ICEServer{{URLs: []string{"stun:" + server}}},
	})
	if err != nil {
		return err
	}
	defer pc.Close()
	if _, err := pc.CreateDataChannel("test", nil); err != nil {
		return err
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		return err
	}
	select {
	case <-gathered:
	case <-time.After(timeout):
		return errors.New("gathering did not complete")
	}
	host, srflx := 0, 0
	for _, line := range strings.Split(pc.LocalDescription().SDP, "\n") {
		if !strings.HasPrefix(line, "a=candidate:") {
			continue
		}
		fmt.Printf("     %s\n", strings.TrimSpace(line))
		switch {
		case strings.Contains(line, " typ host"):
			host++
		case strings.Contains(line, " typ srflx"):
			srflx++
		}
	}
	if srflx == 0 {
		return fmt.Errorf("no srflx candidate (%d host)", host)
	}
	if host == 0 {
		return fmt.Errorf("no host candidate (%d srflx)", srflx)
	}
	return nil
}

func checkDataChannel(timeout time.Duration) error {
	api, err := newAPI(false)
	if err != nil {
		return err
	}
	offerer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	defer offerer.Close()
	answerer, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	defer answerer.Close()

	got := make(chan string, 1)
	answerer.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			_ = dc.SendText("pong:" + string(msg.Data))
		})
	})
	dc, err := offerer.CreateDataChannel("check", nil)
	if err != nil {
		return err
	}
	dc.OnOpen(func() { _ = dc.SendText("ping") })
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		select {
		case got <- string(msg.Data):
		default:
		}
	})

	// Non-trickle, as snowflake does.
	offer, err := offerer.CreateOffer(nil)
	if err != nil {
		return err
	}
	g1 := webrtc.GatheringCompletePromise(offerer)
	if err := offerer.SetLocalDescription(offer); err != nil {
		return err
	}
	<-g1
	if err := answerer.SetRemoteDescription(*offerer.LocalDescription()); err != nil {
		return err
	}
	answer, err := answerer.CreateAnswer(nil)
	if err != nil {
		return err
	}
	g2 := webrtc.GatheringCompletePromise(answerer)
	if err := answerer.SetLocalDescription(answer); err != nil {
		return err
	}
	<-g2
	if err := offerer.SetRemoteDescription(*answerer.LocalDescription()); err != nil {
		return err
	}

	select {
	case m := <-got:
		if m != "pong:ping" {
			return fmt.Errorf("unexpected reply %q", m)
		}
		if p, perr := offerer.SCTP().Transport().ICETransport().GetSelectedCandidatePair(); perr == nil && p != nil {
			fmt.Printf("     selected pair %s\n", p)
		}
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("no reply (ICE state %s, peer state %s)",
			offerer.ICEConnectionState(), offerer.ConnectionState())
	}
}
