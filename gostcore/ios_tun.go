package gostcore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/go-gost/core/chain"
	"github.com/go-gost/core/common/bufpool"
	"github.com/go-gost/core/handler"
	"github.com/go-gost/core/listener"
	"github.com/go-gost/core/logger"
	mdata "github.com/go-gost/core/metadata"
	mdutil "github.com/go-gost/core/metadata/util"
	limiter "github.com/go-gost/x/limiter/traffic/wrapper"
	mdx "github.com/go-gost/x/metadata"
	metrics "github.com/go-gost/x/metrics/wrapper"
	"github.com/go-gost/x/registry"
)

const (
	defaultTunMTU             = 1350
	defaultTunReadBufferSize  = 4096
	defaultTunKeepAlivePeriod = 10 * time.Second
	defaultPacketQueueSize    = 256
	tunKeepAliveHeaderLength  = 20
)

var (
	tunMagicHeader = []byte("GOST")

	// ErrPacketWriterNotSet is returned when a tun service starts without an attached iOS packet bridge.
	ErrPacketWriterNotSet = errors.New("gostcore: PacketWriter is not configured for iOS tun mode")
	// ErrTunNotActive is returned when InjectPacket is called while no iOS tun session is running.
	ErrTunNotActive = errors.New("gostcore: no active tun session")
	// ErrTunQueueFull is returned when the inbound packet queue is full under backpressure.
	ErrTunQueueFull = errors.New("gostcore: tun packet queue full")

	errIOSTun          = errors.New("ios-tun device error")
	errIOSTunNoTarget  = errors.New("gostcore: iOS tun client requires a forwarder target node")
	errIOSTunInvalidIP = errors.New("gostcore: iOS tun metadata requires at least one CIDR in 'net'")
)

// PacketWriter receives raw IPv4/IPv6 packets from gost's tun handler to write
// into Apple's NEPacketTunnelFlow.writePackets(_:withProtocols:).
type PacketWriter interface {
	WritePacket(packet []byte) error
}

type iosTunRoute struct {
	Net     net.IPNet
	Gateway net.IP
}

type iosTunConfig struct {
	Name    string
	Net     []net.IPNet
	Peer    string
	MTU     int
	Gateway net.IP
	Routes  []iosTunRoute
}

var globalTunBridge = &tunBridge{}

type tunBridge struct {
	mu     sync.RWMutex
	writer PacketWriter
	active *iosTunPacketConn
}

func (b *tunBridge) setWriter(w PacketWriter) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.writer = w
}

func (b *tunBridge) getWriter() PacketWriter {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.writer
}

func (b *tunBridge) setActive(c *iosTunPacketConn) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.active = c
}

func (b *tunBridge) clearActive(c *iosTunPacketConn) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.active == c {
		b.active = nil
	}
}

func (b *tunBridge) inject(pkt []byte) error {
	b.mu.RLock()
	c := b.active
	b.mu.RUnlock()
	if c == nil {
		return ErrTunNotActive
	}
	return c.enqueue(pkt)
}

func (b *tunBridge) closeActive() {
	b.mu.Lock()
	c := b.active
	b.active = nil
	b.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

func init() {
	// Replace upstream tun listener/handler with iOS NEPacketTunnelFlow-compatible implementations.
	// This avoids water.New()/ifconfig/route shell-outs and avoids importing x/internal packages.
	registry.ListenerRegistry().Unregister("tun")
	_ = registry.ListenerRegistry().Register("tun", newIOSTunListener)
	registry.HandlerRegistry().Unregister("tun")
	_ = registry.HandlerRegistry().Register("tun", newIOSTunHandler)
}

type iosTunListener struct {
	addr    net.Addr
	cqueue  chan net.Conn
	closed  chan struct{}
	once    sync.Once
	logger  logger.Logger
	config  *iosTunConfig
	rbuf    int
	options listener.Options
	conn    *iosTunPacketConn
}

func newIOSTunListener(opts ...listener.Option) listener.Listener {
	options := listener.Options{}
	for _, opt := range opts {
		opt(&options)
	}
	return &iosTunListener{
		logger:  options.Logger,
		options: options,
	}
}

func (l *iosTunListener) Init(md mdata.Metadata) error {
	l.config, l.rbuf = parseTunMetadata(md)

	network := "udp"
	if isIPv4Addr(l.options.Addr) {
		network = "udp4"
	}
	addr, err := net.ResolveUDPAddr(network, l.options.Addr)
	if err != nil {
		return err
	}
	l.addr = addr

	writer := globalTunBridge.getWriter()
	if writer == nil {
		return ErrPacketWriterNotSet
	}

	l.cqueue = make(chan net.Conn, 1)
	l.closed = make(chan struct{})

	var localIP net.IP
	if len(l.config.Net) > 0 {
		localIP = l.config.Net[0].IP
	}

	pc := newIOSTunPacketConn(writer, l.addr, &net.IPAddr{IP: localIP})
	l.conn = pc
	globalTunBridge.setActive(pc)

	if l.logger != nil {
		l.logger.Infof("ios-tun ready: name=%s, net=%v, mtu=%d", l.config.Name, l.config.Net, l.config.MTU)
	}

	var c net.Conn = pc
	c = metrics.WrapConn(l.options.Service, c)
	c = limiter.WrapConn(l.options.TrafficLimiter, c)
	c = &tunMetadataConn{
		Conn: c,
		md: mdx.NewMetadata(map[string]any{
			"ios_tun_config": l.config,
		}),
	}
	l.cqueue <- c
	return nil
}

func (l *iosTunListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.cqueue:
		return c, nil
	case <-l.closed:
		return nil, listener.ErrClosed
	}
}

func (l *iosTunListener) Addr() net.Addr {
	return l.addr
}

func (l *iosTunListener) Close() error {
	l.once.Do(func() {
		if l.closed != nil {
			close(l.closed)
		}
		if l.conn != nil {
			globalTunBridge.clearActive(l.conn)
			_ = l.conn.Close()
		}
	})
	return nil
}

type iosTunHandler struct {
	hop             chain.Hop
	router          *chain.Router
	bufferSize      int
	keepAlivePeriod time.Duration
	passphrase      string
	options         handler.Options
}

func newIOSTunHandler(opts ...handler.Option) handler.Handler {
	options := handler.Options{}
	for _, opt := range opts {
		opt(&options)
	}
	return &iosTunHandler{
		options: options,
	}
}

func (h *iosTunHandler) Init(md mdata.Metadata) error {
	h.bufferSize = mdutil.GetInt(md, "bufferSize")
	if h.bufferSize <= 0 {
		h.bufferSize = defaultTunReadBufferSize
	}
	if mdutil.GetBool(md, "keepAlive") {
		h.keepAlivePeriod = mdutil.GetDuration(md, "ttl")
		if h.keepAlivePeriod <= 0 {
			h.keepAlivePeriod = defaultTunKeepAlivePeriod
		}
	}
	h.passphrase = mdutil.GetString(md, "passphrase")

	h.router = h.options.Router
	if h.router == nil {
		h.router = chain.NewRouter(chain.LoggerRouterOption(h.options.Logger))
	}
	return nil
}

// Forward implements handler.Forwarder.
func (h *iosTunHandler) Forward(hop chain.Hop) {
	h.hop = hop
}

// Handle implements gost v3.0.0-rc7's L3 tun client wire protocol over UDP
// (4-byte "GOST" magic + 16-byte passphrase + IPv6-mapped IP addresses for keepalive,
// raw IPv4/IPv6 packets thereafter).
func (h *iosTunHandler) Handle(ctx context.Context, conn net.Conn, opts ...handler.HandleOption) error {
	defer conn.Close()

	log := h.options.Logger
	v, _ := conn.(mdata.Metadatable)
	if v == nil || v.Metadata() == nil {
		return errors.New("ios-tun: missing connection metadata")
	}
	cfg, _ := v.Metadata().Get("ios_tun_config").(*iosTunConfig)
	if cfg == nil {
		return errors.New("ios-tun: missing tun config")
	}

	var ips []net.IP
	for _, ipNet := range cfg.Net {
		ips = append(ips, ipNet.IP)
	}
	if len(ips) == 0 {
		return errIOSTunInvalidIP
	}

	var target *chain.Node
	if h.hop != nil {
		target = h.hop.Select(ctx)
	}
	if target == nil {
		return errIOSTunNoTarget
	}

	if log != nil {
		log.Infof("ios-tun client %s >> %s", conn.RemoteAddr(), target.Addr)
	}

	for {
		err := func() error {
			cc, err := h.router.Dial(ctx, "udp", target.Addr)
			if err != nil {
				return err
			}
			defer cc.Close()

			kctx, cancel := context.WithCancel(ctx)
			defer cancel()

			go h.keepAlive(kctx, cc, ips, log)
			return h.transportClient(conn, cc, log)
		}()
		if err == errIOSTun {
			return nil
		}
		if ctx.Err() != nil {
			return nil
		}
		if log != nil && err != nil {
			log.Errorf("ios-tun relay error: %v", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}

func (h *iosTunHandler) keepAlive(ctx context.Context, conn net.Conn, ips []net.IP, log logger.Logger) {
	data := bufpool.Get(tunKeepAliveHeaderLength + len(ips)*net.IPv6len)
	defer bufpool.Put(data)

	copy((*data)[:4], tunMagicHeader)
	copy((*data)[4:20], []byte(h.passphrase))
	pos := 20
	for _, ip := range ips {
		copy((*data)[pos:pos+net.IPv6len], ip.To16())
		pos += net.IPv6len
	}
	if _, err := conn.Write(*data); err != nil {
		return
	}
	if h.keepAlivePeriod <= 0 {
		return
	}

	_ = conn.SetReadDeadline(time.Now().Add(h.keepAlivePeriod * 3))
	ticker := time.NewTicker(h.keepAlivePeriod)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if _, err := conn.Write(*data); err != nil {
				return
			}
			if log != nil {
				log.Debug("ios-tun keepalive sent")
			}
		case <-ctx.Done():
			return
		}
	}
}

func (h *iosTunHandler) transportClient(tun io.ReadWriter, conn net.Conn, log logger.Logger) error {
	errc := make(chan error, 2)

	go func() {
		for {
			b := bufpool.Get(h.bufferSize)
			n, err := tun.Read(*b)
			if err != nil {
				bufpool.Put(b)
				errc <- errIOSTun
				return
			}
			if isIPv4Packet((*b)[:n]) || isIPv6Packet((*b)[:n]) {
				if _, err := conn.Write((*b)[:n]); err != nil {
					bufpool.Put(b)
					errc <- err
					return
				}
			} else if log != nil {
				log.Warn("ios-tun: unknown outbound packet discarded")
			}
			bufpool.Put(b)
		}
	}()

	go func() {
		for {
			b := bufpool.Get(h.bufferSize)
			n, err := conn.Read(*b)
			if err != nil {
				bufpool.Put(b)
				errc <- err
				return
			}
			if n == tunKeepAliveHeaderLength && bytes.Equal((*b)[:4], tunMagicHeader) {
				if h.keepAlivePeriod > 0 {
					_ = conn.SetReadDeadline(time.Now().Add(h.keepAlivePeriod * 3))
				}
				bufpool.Put(b)
				continue
			}
			if isIPv4Packet((*b)[:n]) || isIPv6Packet((*b)[:n]) {
				if _, err := tun.Write((*b)[:n]); err != nil {
					bufpool.Put(b)
					errc <- errIOSTun
					return
				}
			} else if log != nil {
				log.Warn("ios-tun: unknown inbound packet discarded")
			}
			bufpool.Put(b)
		}
	}()

	err := <-errc
	if err == io.EOF {
		return nil
	}
	return err
}

type iosTunPacketConn struct {
	writer    PacketWriter
	laddr     net.Addr
	raddr     net.Addr
	readCh    chan []byte
	closed    chan struct{}
	closeOnce sync.Once
}

func newIOSTunPacketConn(writer PacketWriter, laddr, raddr net.Addr) *iosTunPacketConn {
	return &iosTunPacketConn{
		writer: writer,
		laddr:  laddr,
		raddr:  raddr,
		readCh: make(chan []byte, defaultPacketQueueSize),
		closed: make(chan struct{}),
	}
}

func (c *iosTunPacketConn) enqueue(pkt []byte) error {
	if len(pkt) == 0 {
		return nil
	}
	cp := make([]byte, len(pkt))
	copy(cp, pkt)

	select {
	case <-c.closed:
		return io.EOF
	default:
	}

	select {
	case c.readCh <- cp:
		return nil
	case <-c.closed:
		return io.EOF
	default:
		return ErrTunQueueFull
	}
}

func (c *iosTunPacketConn) Read(b []byte) (int, error) {
	select {
	case pkt := <-c.readCh:
		n := copy(b, pkt)
		return n, nil
	case <-c.closed:
		return 0, io.EOF
	}
}

func (c *iosTunPacketConn) Write(b []byte) (int, error) {
	select {
	case <-c.closed:
		return 0, io.ErrClosedPipe
	default:
	}
	if len(b) == 0 {
		return 0, nil
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	if err := c.writer.WritePacket(cp); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (c *iosTunPacketConn) Close() error {
	c.closeOnce.Do(func() {
		close(c.closed)
	})
	return nil
}

func (c *iosTunPacketConn) LocalAddr() net.Addr  { return c.laddr }
func (c *iosTunPacketConn) RemoteAddr() net.Addr { return c.raddr }

func (c *iosTunPacketConn) SetDeadline(time.Time) error {
	return &net.OpError{Op: "set", Net: "tun", Err: errors.New("deadline not supported")}
}

func (c *iosTunPacketConn) SetReadDeadline(time.Time) error {
	return &net.OpError{Op: "set", Net: "tun", Err: errors.New("deadline not supported")}
}

func (c *iosTunPacketConn) SetWriteDeadline(time.Time) error {
	return &net.OpError{Op: "set", Net: "tun", Err: errors.New("deadline not supported")}
}

type tunMetadataConn struct {
	net.Conn
	md mdata.Metadata
}

func (c *tunMetadataConn) Metadata() mdata.Metadata {
	return c.md
}

func parseTunMetadata(md mdata.Metadata) (*iosTunConfig, int) {
	rbuf := mdutil.GetInt(md, "tun.rbuf", "rbuf", "readBufferSize")
	if rbuf <= 0 {
		rbuf = defaultTunReadBufferSize
	}

	cfg := &iosTunConfig{
		Name: mdutil.GetString(md, "name"),
		Peer: mdutil.GetString(md, "peer"),
		MTU:  mdutil.GetInt(md, "mtu"),
	}
	if cfg.Name == "" {
		cfg.Name = "utun"
	}
	if cfg.MTU <= 0 {
		cfg.MTU = defaultTunMTU
	}
	if gw := mdutil.GetString(md, "gw"); gw != "" {
		cfg.Gateway = net.ParseIP(gw)
	}

	for _, s := range strings.Split(mdutil.GetString(md, "net"), ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		ip, ipNet, err := net.ParseCIDR(s)
		if err != nil {
			continue
		}
		cfg.Net = append(cfg.Net, net.IPNet{
			IP:   ip,
			Mask: ipNet.Mask,
		})
	}

	for _, s := range strings.Split(mdutil.GetString(md, "route"), ",") {
		_, ipNet, _ := net.ParseCIDR(strings.TrimSpace(s))
		if ipNet == nil {
			continue
		}
		cfg.Routes = append(cfg.Routes, iosTunRoute{
			Net:     *ipNet,
			Gateway: cfg.Gateway,
		})
	}

	for _, s := range mdutil.GetStrings(md, "routes") {
		ss := strings.SplitN(s, " ", 2)
		if len(ss) != 2 {
			continue
		}
		_, ipNet, _ := net.ParseCIDR(strings.TrimSpace(ss[0]))
		if ipNet == nil {
			continue
		}
		gw := net.ParseIP(ss[1])
		if gw == nil {
			gw = cfg.Gateway
		}
		cfg.Routes = append(cfg.Routes, iosTunRoute{
			Net:     *ipNet,
			Gateway: gw,
		})
	}

	return cfg, rbuf
}

func isIPv4Addr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.To4() != nil
}

func isIPv4Packet(pkt []byte) bool {
	return len(pkt) >= 20 && (pkt[0]>>4) == 4
}

func isIPv6Packet(pkt []byte) bool {
	return len(pkt) >= 40 && (pkt[0]>>4) == 6
}
