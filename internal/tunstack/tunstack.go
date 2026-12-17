// Package tunstack turns the IP packets of a TUN device back into TCP
// connections and UDP flows, using gVisor's user-space network stack, and
// hands each to a Handler. Every destination address is accepted, so the
// stack stands in for the whole Internet.
package tunstack

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// Handler receives what applications send into the TUN device. src is the
// application's address, dst where it wanted to go. Handlers own conn and
// must close it.
type Handler interface {
	HandleTCP(conn net.Conn, src, dst netip.AddrPort)
	HandleUDP(conn net.Conn, src, dst netip.AddrPort)
}

// Stack is a running gVisor stack attached to a TUN device.
type Stack struct {
	dev    tun.Device
	ep     *channel.Endpoint
	s      *stack.Stack
	h      Handler
	log    *slog.Logger
	mtu    int
	cancel context.CancelFunc
	wg     sync.WaitGroup
	udp    flowTable
}

const nicID = 1

// offset leaves room in each buffer for headers some TUN drivers need
// (macOS utun prepends 4 bytes).
const offset = 16

// New starts a stack on dev. Close stops it but leaves dev open.
func New(dev tun.Device, h Handler, log *slog.Logger) (*Stack, error) {
	if log == nil {
		log = slog.Default()
	}
	mtu, err := dev.MTU()
	if err != nil || mtu <= 0 {
		mtu = 1500
	}
	st := &Stack{dev: dev, h: h, log: log, mtu: mtu}
	st.ep = channel.New(1024, uint32(mtu), "")
	st.s = stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4, icmp.NewProtocol6},
		HandleLocal:        false,
	})
	sack := tcpip.TCPSACKEnabled(true)
	st.s.SetTransportProtocolOption(tcp.ProtocolNumber, &sack)
	// Larger buffers keep fast downloads from stalling in the stack.
	rcv := tcpip.TCPReceiveBufferSizeRangeOption{Min: 4 << 10, Default: 1 << 20, Max: 8 << 20}
	st.s.SetTransportProtocolOption(tcp.ProtocolNumber, &rcv)
	snd := tcpip.TCPSendBufferSizeRangeOption{Min: 4 << 10, Default: 1 << 20, Max: 8 << 20}
	st.s.SetTransportProtocolOption(tcp.ProtocolNumber, &snd)

	if e := st.s.CreateNIC(nicID, st.ep); e != nil {
		return nil, errors.New("create NIC: " + e.String())
	}
	// Accept packets for any address and answer from any address.
	st.s.SetPromiscuousMode(nicID, true)
	st.s.SetSpoofing(nicID, true)
	st.s.SetRouteTable([]tcpip.Route{
		{Destination: header.IPv4EmptySubnet, NIC: nicID},
		{Destination: header.IPv6EmptySubnet, NIC: nicID},
	})

	tcpFwd := tcp.NewForwarder(st.s, 0, 2048, st.onTCP)
	st.s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcpFwd.HandlePacket)
	udpFwd := udp.NewForwarder(st.s, st.onUDP)
	st.s.SetTransportProtocolHandler(udp.ProtocolNumber, udpFwd.HandlePacket)

	ctx, cancel := context.WithCancel(context.Background())
	st.cancel = cancel
	st.udp.max = MaxUDPFlows
	st.wg.Add(3)
	go st.fromDevice()
	go st.toDevice(ctx)
	go st.reapUDP(ctx)
	return st, nil
}

func addrPort(a tcpip.Address, port uint16) netip.AddrPort {
	ip, _ := netip.AddrFromSlice(a.AsSlice())
	return netip.AddrPortFrom(ip.Unmap(), port)
}

func (st *Stack) onTCP(r *tcp.ForwarderRequest) {
	id := r.ID()
	var wq waiter.Queue
	ep, e := r.CreateEndpoint(&wq)
	if e != nil {
		r.Complete(true) // reset: the application sees "connection refused"
		return
	}
	r.Complete(false)
	ep.SocketOptions().SetKeepAlive(true)
	conn := gonet.NewTCPConn(&wq, ep)
	src := addrPort(id.RemoteAddress, id.RemotePort)
	dst := addrPort(id.LocalAddress, id.LocalPort)
	go st.h.HandleTCP(conn, src, dst)
}

func (st *Stack) onUDP(r *udp.ForwarderRequest) {
	id := r.ID()
	var wq waiter.Queue
	ep, e := r.CreateEndpoint(&wq)
	if e != nil {
		return
	}
	src := addrPort(id.RemoteAddress, id.RemotePort)
	dst := addrPort(id.LocalAddress, id.LocalPort)
	f := newUDPFlow(&st.udp, gonet.NewUDPConn(&wq, ep), &wq, ep, dst.Port())
	st.udp.add(f)
	go st.h.HandleUDP(f, src, dst)
}

// fromDevice moves packets from the TUN device into the stack.
func (st *Stack) fromDevice() {
	defer st.wg.Done()
	batch := st.dev.BatchSize()
	bufs := make([][]byte, batch)
	sizes := make([]int, batch)
	for i := range bufs {
		bufs[i] = make([]byte, offset+st.mtu+64)
	}
	for {
		n, err := st.dev.Read(bufs, sizes, offset)
		if err != nil {
			if !errors.Is(err, tun.ErrTooManySegments) {
				return // device closed
			}
			continue
		}
		for i := 0; i < n; i++ {
			pkt := bufs[i][offset : offset+sizes[i]]
			if len(pkt) == 0 {
				continue
			}
			pb := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(pkt)})
			switch pkt[0] >> 4 {
			case 4:
				st.ep.InjectInbound(header.IPv4ProtocolNumber, pb)
			case 6:
				st.ep.InjectInbound(header.IPv6ProtocolNumber, pb)
			}
			pb.DecRef()
		}
	}
}

// toDevice moves the stack's outgoing packets to the TUN device.
func (st *Stack) toDevice(ctx context.Context) {
	defer st.wg.Done()
	buf := make([]byte, offset+st.mtu+64)
	for {
		pb := st.ep.ReadContext(ctx)
		if pb == nil {
			return // stopped
		}
		n := 0
		for _, s := range pb.AsSlices() {
			n += copy(buf[offset+n:], s)
		}
		pb.DecRef()
		if _, err := st.dev.Write([][]byte{buf[:offset+n]}, offset); err != nil {
			st.log.Debug("tun write", "err", err)
		}
	}
}

// Close stops the stack. Close the device first: that ends the reading
// goroutine, which Close waits for (at most 3 seconds).
func (st *Stack) Close() {
	st.cancel()
	st.udp.closeAll()
	st.ep.Close()
	st.s.Close()
	done := make(chan struct{})
	go func() { st.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}
