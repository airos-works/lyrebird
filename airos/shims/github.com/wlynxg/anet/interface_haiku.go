//go:build haiku

// Network interface enumeration for Haiku.
//
// The air/OS Go toolchain builds package net's interface code from
// interface_stub.go on Haiku, so net.Interfaces and net.InterfaceAddrs
// return empty lists. pion (ICE host candidates, through
// pion/transport's stdnet) enumerates interfaces through this package, so
// it is implemented here with the ioctls Haiku's own getifaddrs(3) and
// BNetworkInterface use:
//
//   - SIOCGIFCOUNT / SIOCGIFCONF on an AF_INET socket for the interface
//     names,
//   - SIOCGIFINDEX, SIOCGIFFLAGS, SIOCGIFMTU for each interface,
//   - SIOCGIFADDR on an AF_LINK socket for the hardware address,
//   - B_SOCKET_COUNT_ALIASES / B_SOCKET_GET_ALIAS for every address of an
//     interface, IPv4 and IPv6 alike (SIOCGIFCONF reports only the first
//     address of one family).
//
// Structure layouts are those of headers/posix/net/if.h and
// headers/posix/sys/socket.h on the 64-bit architectures.

package anet

import (
	"errors"
	"net"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	haikuSIOCGIFADDR          = 8903
	haikuSIOCGIFFLAGS         = 8907
	haikuSIOCGIFCOUNT         = 8910
	haikuSIOCGIFCONF          = 8911
	haikuSIOCGIFINDEX         = 8912
	haikuSIOCGIFMTU           = 8922
	haikuB_SOCKET_GET_ALIAS   = 8948
	haikuB_SOCKET_COUNT_ALIAS = 8949

	haikuIF_NAMESIZE = 32

	haikuIFF_UP          = 0x0001
	haikuIFF_BROADCAST   = 0x0002
	haikuIFF_LOOPBACK    = 0x0008
	haikuIFF_POINTOPOINT = 0x0010
	haikuIFF_LINK        = 0x1000
	haikuIFF_MULTICAST   = 0x8000
)

// haikuIfreq is struct ifreq: a 32-byte name and a union whose largest
// member (struct ifreq_stats) makes it 56 bytes.
type haikuIfreq struct {
	Name [haikuIF_NAMESIZE]byte
	Data [56]byte
}

// haikuIfconf is struct ifconf.
type haikuIfconf struct {
	Len int32
	_   int32
	Buf uintptr
}

// haikuSockaddrStorage is struct sockaddr_storage.
type haikuSockaddrStorage [128]byte

// haikuIfaliasreq is struct ifaliasreq.
type haikuIfaliasreq struct {
	Name  [haikuIF_NAMESIZE]byte
	Index int32
	_     int32
	Addr  haikuSockaddrStorage
	Dst   haikuSockaddrStorage
	Mask  haikuSockaddrStorage
	Flags uint32
	_     int32
}

func init() {
	// Catch a layout mistake at start-up rather than with garbage results.
	if unsafe.Sizeof(haikuIfreq{}) != 88 || unsafe.Sizeof(haikuIfconf{}) != 16 ||
		unsafe.Sizeof(haikuIfaliasreq{}) != 432 || unsafe.Offsetof(haikuIfaliasreq{}.Mask) != 296 {
		panic("anet: unexpected Haiku ifreq/ifaliasreq layout")
	}
}

func haikuSocket(family int) (int, error) {
	return syscall.Socket(family, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
}

func haikuIoctl(fd int, req uint, arg unsafe.Pointer, size uintptr) error {
	return unix.IoctlPtrSize(fd, req, arg, size)
}

func haikuSetName(dst *[haikuIF_NAMESIZE]byte, name string) error {
	if len(name) >= haikuIF_NAMESIZE {
		return errors.New("anet: interface name too long")
	}
	*dst = [haikuIF_NAMESIZE]byte{}
	copy(dst[:], name)
	return nil
}

func haikuName(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}

func haikuIfreqInt(fd int, req uint, name string) (int, error) {
	var r haikuIfreq
	if err := haikuSetName(&r.Name, name); err != nil {
		return 0, err
	}
	if err := haikuIoctl(fd, req, unsafe.Pointer(&r), unsafe.Sizeof(r)); err != nil {
		return 0, err
	}
	return int(*(*int32)(unsafe.Pointer(&r.Data[0]))), nil
}

// haikuInterfaceNames lists the names of all interfaces with SIOCGIFCONF.
func haikuInterfaceNames(fd int) ([]string, error) {
	var conf haikuIfconf
	conf.Len = 4
	if err := haikuIoctl(fd, haikuSIOCGIFCOUNT, unsafe.Pointer(&conf), unsafe.Sizeof(conf)); err != nil {
		return nil, err
	}
	count := int(int32(conf.Buf)) // ifc_value shares the union with ifc_buf
	if count <= 0 {
		return nil, nil
	}
	// Room for a few interfaces appearing between the two calls, and for
	// entries larger than sizeof(ifreq) (an address longer than its union).
	buf := make([]byte, (count+4)*int(unsafe.Sizeof(haikuIfreq{}))*2)
	conf = haikuIfconf{Len: int32(len(buf)), Buf: uintptr(unsafe.Pointer(&buf[0]))}
	if err := haikuIoctl(fd, haikuSIOCGIFCONF, unsafe.Pointer(&conf), unsafe.Sizeof(conf)); err != nil {
		return nil, err
	}
	n := int(conf.Len)
	if n > len(buf) {
		n = len(buf)
	}
	var names []string
	ifreqSize := int(unsafe.Sizeof(haikuIfreq{}))
	for off := 0; off+haikuIF_NAMESIZE+2 <= n; {
		name := haikuName(buf[off : off+haikuIF_NAMESIZE])
		saLen := int(buf[off+haikuIF_NAMESIZE])
		size := haikuIF_NAMESIZE + saLen
		if size < ifreqSize {
			size = ifreqSize
		}
		if name != "" {
			names = append(names, name)
		}
		off += size
	}
	return names, nil
}

func haikuFlags(f int) net.Flags {
	var flags net.Flags
	if f&haikuIFF_UP != 0 {
		flags |= net.FlagUp
	}
	if f&haikuIFF_LINK != 0 {
		flags |= net.FlagRunning
	}
	if f&haikuIFF_BROADCAST != 0 {
		flags |= net.FlagBroadcast
	}
	if f&haikuIFF_LOOPBACK != 0 {
		flags |= net.FlagLoopback
	}
	if f&haikuIFF_POINTOPOINT != 0 {
		flags |= net.FlagPointToPoint
	}
	if f&haikuIFF_MULTICAST != 0 {
		flags |= net.FlagMulticast
	}
	return flags
}

// haikuHardwareAddr reads the link-level address (struct sockaddr_dl)
// with SIOCGIFADDR on an AF_LINK socket; linkFD < 0 skips it.
func haikuHardwareAddr(linkFD int, name string) net.HardwareAddr {
	if linkFD < 0 {
		return nil
	}
	var r haikuIfreq
	if haikuSetName(&r.Name, name) != nil {
		return nil
	}
	if haikuIoctl(linkFD, haikuSIOCGIFADDR, unsafe.Pointer(&r), unsafe.Sizeof(r)) != nil {
		return nil
	}
	// sdl_len, sdl_family, sdl_e_type[2], sdl_index[4], sdl_type,
	// sdl_nlen, sdl_alen, sdl_slen, sdl_data[]
	sa := r.Data[:]
	if sa[1] != syscall.AF_LINK {
		return nil
	}
	nlen, alen := int(sa[9]), int(sa[10])
	if alen == 0 || 12+nlen+alen > len(sa) {
		return nil
	}
	hw := make(net.HardwareAddr, alen)
	copy(hw, sa[12+nlen:12+nlen+alen])
	return hw
}

// Interfaces returns a list of the system's network interfaces.
func Interfaces() ([]net.Interface, error) {
	fd, err := haikuSocket(syscall.AF_INET)
	if err != nil {
		return nil, &net.OpError{Op: "route", Net: "ip+net", Err: err}
	}
	defer syscall.Close(fd)
	names, err := haikuInterfaceNames(fd)
	if err != nil {
		return nil, &net.OpError{Op: "route", Net: "ip+net", Err: err}
	}
	linkFD, err := haikuSocket(syscall.AF_LINK)
	if err != nil {
		linkFD = -1
	} else {
		defer syscall.Close(linkFD)
	}

	ifs := make([]net.Interface, 0, len(names))
	for _, name := range names {
		index, err := haikuIfreqInt(fd, haikuSIOCGIFINDEX, name)
		if err != nil {
			// Gone since SIOCGIFCONF.
			continue
		}
		flags, _ := haikuIfreqInt(fd, haikuSIOCGIFFLAGS, name)
		mtu, _ := haikuIfreqInt(fd, haikuSIOCGIFMTU, name)
		ifs = append(ifs, net.Interface{
			Index:        index,
			MTU:          mtu,
			Name:         name,
			HardwareAddr: haikuHardwareAddr(linkFD, name),
			Flags:        haikuFlags(flags),
		})
	}
	return ifs, nil
}

// haikuSockaddrIP returns the IP of a struct sockaddr_in or sockaddr_in6,
// or nil for any other family.
func haikuSockaddrIP(sa *haikuSockaddrStorage) net.IP {
	switch int(sa[1]) {
	case syscall.AF_INET:
		// sin_len, sin_family, sin_port[2], sin_addr[4]
		return net.IPv4(sa[4], sa[5], sa[6], sa[7]).To4()
	case syscall.AF_INET6:
		// sin6_len, sin6_family, sin6_port[2], sin6_flowinfo[4], sin6_addr[16]
		ip := make(net.IP, net.IPv6len)
		copy(ip, sa[8:24])
		return ip
	}
	return nil
}

func haikuAddrsOf(fd int, name string) ([]net.Addr, error) {
	count, err := haikuIfreqInt(fd, haikuB_SOCKET_COUNT_ALIAS, name)
	if err != nil {
		return nil, err
	}
	var addrs []net.Addr
	for i := 0; i < count; i++ {
		var r haikuIfaliasreq
		if err := haikuSetName(&r.Name, name); err != nil {
			return nil, err
		}
		r.Index = int32(i)
		if haikuIoctl(fd, haikuB_SOCKET_GET_ALIAS, unsafe.Pointer(&r), unsafe.Sizeof(r)) != nil {
			// Removed since B_SOCKET_COUNT_ALIASES.
			continue
		}
		ip := haikuSockaddrIP(&r.Addr)
		if ip == nil || ip.IsUnspecified() {
			// AF_UNSPEC placeholder of an unconfigured interface.
			continue
		}
		var mask net.IPMask
		if m := haikuSockaddrIP(&r.Mask); m != nil && len(m) == len(ip) {
			mask = net.IPMask(m)
		} else {
			mask = net.CIDRMask(len(ip)*8, len(ip)*8)
		}
		addrs = append(addrs, &net.IPNet{IP: ip, Mask: mask})
	}
	return addrs, nil
}

// InterfaceAddrs returns a list of the system's unicast interface
// addresses.
//
// The returned list does not identify the associated interface; use
// Interfaces and InterfaceAddrsByInterface for more detail.
func InterfaceAddrs() ([]net.Addr, error) {
	ifs, err := Interfaces()
	if err != nil {
		return nil, err
	}
	var addrs []net.Addr
	for i := range ifs {
		a, err := InterfaceAddrsByInterface(&ifs[i])
		if err != nil {
			continue
		}
		addrs = append(addrs, a...)
	}
	return addrs, nil
}

// InterfaceAddrsByInterface returns a list of the system's unicast
// interface addresses by specific interface.
func InterfaceAddrsByInterface(ifi *net.Interface) ([]net.Addr, error) {
	if ifi == nil {
		return InterfaceAddrs()
	}
	fd, err := haikuSocket(syscall.AF_INET)
	if err != nil {
		return nil, &net.OpError{Op: "route", Net: "ip+net", Err: err}
	}
	defer syscall.Close(fd)
	addrs, err := haikuAddrsOf(fd, ifi.Name)
	if err != nil {
		return nil, &net.OpError{Op: "route", Net: "ip+net", Err: err}
	}
	return addrs, nil
}

// InterfaceByIndex returns the interface specified by index.
func InterfaceByIndex(index int) (*net.Interface, error) {
	ifs, err := Interfaces()
	if err != nil {
		return nil, err
	}
	for i := range ifs {
		if ifs[i].Index == index {
			return &ifs[i], nil
		}
	}
	return nil, &net.OpError{Op: "route", Net: "ip+net", Err: errors.New("no such network interface")}
}

// InterfaceByName returns the interface specified by name.
func InterfaceByName(name string) (*net.Interface, error) {
	ifs, err := Interfaces()
	if err != nil {
		return nil, err
	}
	for i := range ifs {
		if ifs[i].Name == name {
			return &ifs[i], nil
		}
	}
	return nil, &net.OpError{Op: "route", Net: "ip+net", Err: errors.New("no such network interface")}
}

func SetAndroidVersion(version uint) {}
