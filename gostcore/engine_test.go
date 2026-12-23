package gostcore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type captureLogHandler struct {
	mu      sync.Mutex
	entries []string
}

func (c *captureLogHandler) OnLog(level, message string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = append(c.entries, level+": "+message)
}

func (c *captureLogHandler) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

type capturePacketWriter struct {
	mu      sync.Mutex
	packets [][]byte
	ch      chan []byte
}

func newCapturePacketWriter() *capturePacketWriter {
	return &capturePacketWriter{
		ch: make(chan []byte, 16),
	}
}

func (w *capturePacketWriter) WritePacket(pkt []byte) error {
	cp := make([]byte, len(pkt))
	copy(cp, pkt)
	w.mu.Lock()
	w.packets = append(w.packets, cp)
	w.mu.Unlock()
	select {
	case w.ch <- cp:
	default:
	}
	return nil
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find free tcp port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func freeUDPPort(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find free udp port: %v", err)
	}
	defer pc.Close()
	return pc.LocalAddr().(*net.UDPAddr).Port
}

func makeIPv4UDPStubPacket(src, dst net.IP) []byte {
	// Minimal valid 20-byte IPv4 header + 8-byte UDP header (total len = 28).
	pkt := make([]byte, 28)
	pkt[0] = 0x45 // version=4, ihl=5
	pkt[2] = 0x00
	pkt[3] = 28
	pkt[8] = 64 // TTL
	pkt[9] = 17 // UDP
	copy(pkt[12:16], src.To4())
	copy(pkt[16:20], dst.To4())
	// src port 12345, dst port 53, len 8
	pkt[20], pkt[21] = 0x30, 0x39
	pkt[22], pkt[23] = 0x00, 0x35
	pkt[24], pkt[25] = 0x00, 0x08
	return pkt
}

func TestVersionAndValidation(t *testing.T) {
	if got := GetVersion(); got != "3.0.0-rc7" {
		t.Fatalf("expected version 3.0.0-rc7, got %q", got)
	}

	if err := ValidateYAML(""); err == nil {
		t.Fatal("expected error for empty YAML")
	}
	if err := ValidateYAML("services: []"); err == nil {
		t.Fatal("expected error for empty services")
	}
	if err := ValidateYAML(`
services:
- name: unsupported-tap
  addr: ":0"
  handler:
    type: tap
  listener:
    type: tap
`); err == nil {
		t.Fatal("expected error for unsupported tap listener/handler on iOS")
	}
	if err := ValidateYAML(`
services:
- name: bad-listener
  addr: ":0"
  listener:
    type: nonexistent
`); err == nil {
		t.Fatal("expected error for unknown listener type")
	}
	if err := ValidateYAML(`
services:
- name: dup
  addr: "127.0.0.1:0"
- name: dup
  addr: "127.0.0.1:0"
`); err == nil {
		t.Fatal("expected error for duplicate service names")
	}
	if err := ValidateYAML(`
services:
- name: ok-http
  addr: "127.0.0.1:8080"
  handler:
    type: http
  listener:
    type: tcp
`); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
}

func TestConvertCLIToYAML(t *testing.T) {
	yamlOut, err := ConvertCLIToYAML(
		"-L http://127.0.0.1:8080\n# comment\n-L socks5://user:pass@127.0.0.1:1080",
		"-F relay+tls://proxy.example.com:443?secure=true&bypass=127.0.0.1,localhost",
	)
	if err != nil {
		t.Fatalf("ConvertCLIToYAML failed: %v", err)
	}
	for _, want := range []string{"services:", "chains:", "bypasses:", "service-0", "service-1", "relay", "tls"} {
		if !strings.Contains(yamlOut, want) {
			t.Fatalf("expected converted YAML to contain %q, got:\n%s", want, yamlOut)
		}
	}
	if err := ValidateYAML(yamlOut); err != nil {
		t.Fatalf("converted YAML failed validation: %v\n%s", err, yamlOut)
	}
}

func TestHTTPProxyChainingAndRestart(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello-from-gost-ios")
	}))
	defer upstream.Close()

	hopPort := freeTCPPort(t)
	localPort := freeTCPPort(t)

	engine := NewEngine()
	logs := &captureLogHandler{}
	engine.SetLogHandler(logs)
	engine.SetLogLevel("debug")

	// Run two start/stop cycles to ensure registries are cleanly released (no ErrDup).
	for cycle := 1; cycle <= 2; cycle++ {
		yamlCfg := fmt.Sprintf(`
services:
- name: upstream-socks
  addr: "127.0.0.1:%d"
  handler:
    type: socks5
  listener:
    type: tcp
- name: local-http
  addr: "127.0.0.1:%d"
  handler:
    type: http
    chain: local-chain
  listener:
    type: tcp
chains:
- name: local-chain
  hops:
  - name: hop-0
    nodes:
    - name: node-0
      addr: "127.0.0.1:%d"
      connector:
        type: socks5
      dialer:
        type: tcp
`, hopPort, localPort, hopPort)

		if err := engine.StartYAML(yamlCfg); err != nil {
			t.Fatalf("cycle %d StartYAML failed: %v", cycle, err)
		}
		if !engine.IsRunning() {
			t.Fatalf("cycle %d expected engine running", cycle)
		}
		if err := engine.StartYAML(yamlCfg); err != ErrAlreadyRunning {
			t.Fatalf("cycle %d expected ErrAlreadyRunning, got %v", cycle, err)
		}

		proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", localPort))
		client := &http.Client{
			Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
			Timeout:   5 * time.Second,
		}
		resp, err := client.Get(upstream.URL)
		if err != nil {
			_ = engine.Stop()
			t.Fatalf("cycle %d HTTP request through gost chain failed: %v", cycle, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		client.CloseIdleConnections()

		if string(body) != "hello-from-gost-ios" {
			_ = engine.Stop()
			t.Fatalf("cycle %d unexpected body: %q", cycle, string(body))
		}

		var stats StatsSnapshot
		if err := json.Unmarshal([]byte(engine.GetStatsJSON()), &stats); err != nil {
			_ = engine.Stop()
			t.Fatalf("cycle %d decode stats: %v", cycle, err)
		}
		if !stats.Running || stats.ServicesCount != 2 || stats.BytesIn == 0 || stats.BytesOut == 0 || stats.RequestsTotal == 0 {
			_ = engine.Stop()
			t.Fatalf("cycle %d unexpected stats: %+v", cycle, stats)
		}

		var services []ActiveServiceInfo
		if err := json.Unmarshal([]byte(engine.GetActiveServicesJSON()), &services); err != nil {
			_ = engine.Stop()
			t.Fatalf("cycle %d decode services: %v", cycle, err)
		}
		if len(services) != 2 {
			_ = engine.Stop()
			t.Fatalf("cycle %d expected 2 active services, got %d", cycle, len(services))
		}

		if err := engine.Stop(); err != nil {
			t.Fatalf("cycle %d Stop failed: %v", cycle, err)
		}
		if engine.IsRunning() {
			t.Fatalf("cycle %d expected engine stopped", cycle)
		}
	}

	if logs.count() == 0 {
		t.Fatal("expected captured log callbacks")
	}
	var recent []LogEntry
	if err := json.Unmarshal([]byte(engine.GetRecentLogsJSON(20)), &recent); err != nil {
		t.Fatalf("decode recent logs: %v", err)
	}
	if len(recent) == 0 {
		t.Fatal("expected non-empty recent logs ring buffer")
	}
	engine.ClearLogs()
	if got := engine.GetRecentLogsJSON(20); got != "[]" {
		t.Fatalf("expected cleared logs '[]', got %s", got)
	}
}

func TestStartCLIForwarding(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "cli-ok")
	}))
	defer upstream.Close()

	localPort := freeTCPPort(t)
	engine := NewEngine()
	if err := engine.StartCLI(fmt.Sprintf("http://127.0.0.1:%d", localPort), ""); err != nil {
		t.Fatalf("StartCLI failed: %v", err)
	}
	defer engine.Stop()

	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", localPort))
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
		Timeout:   5 * time.Second,
	}
	resp, err := client.Get(upstream.URL)
	if err != nil {
		t.Fatalf("HTTP GET via CLI-configured gost failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	client.CloseIdleConnections()

	if string(body) != "cli-ok" {
		t.Fatalf("expected 'cli-ok', got %q", string(body))
	}
}

func TestIOSTunPacketBridgeRoundTrip(t *testing.T) {
	serverPort := freeUDPPort(t)
	serverConn, err := net.ListenPacket("udp", fmt.Sprintf("127.0.0.1:%d", serverPort))
	if err != nil {
		t.Fatalf("listen mock tun udp server: %v", err)
	}
	defer serverConn.Close()

	gotKeepAlive := make(chan []byte, 1)
	gotPayload := make(chan []byte, 1)

	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := serverConn.ReadFrom(buf)
			if err != nil {
				return
			}
			pkt := make([]byte, n)
			copy(pkt, buf[:n])
			if n >= 4 && bytes.Equal(pkt[:4], []byte("GOST")) {
				select {
				case gotKeepAlive <- pkt:
				default:
				}
				continue
			}
			select {
			case gotPayload <- pkt:
			default:
			}
			// Echo packet back to gost tun client.
			_, _ = serverConn.WriteTo(pkt, addr)
		}
	}()

	engine := NewEngine()
	// Without PacketWriter configured, starting a tun service must fail cleanly.
	engine.SetPacketWriter(nil)
	tunCfg := fmt.Sprintf("tun://127.0.0.1:0/127.0.0.1:%d?net=10.0.0.2/24&mtu=1350&keepAlive=true&ttl=10s", serverPort)
	if err := engine.StartCLI(tunCfg, ""); err == nil {
		_ = engine.Stop()
		t.Fatal("expected error starting tun without PacketWriter")
	}

	pw := newCapturePacketWriter()
	engine.SetPacketWriter(pw)
	if err := engine.StartCLI(tunCfg, ""); err != nil {
		t.Fatalf("StartCLI tun with PacketWriter failed: %v", err)
	}
	defer engine.Stop()

	select {
	case ka := <-gotKeepAlive:
		if len(ka) < 20 || !bytes.Equal(ka[:4], []byte("GOST")) {
			t.Fatalf("unexpected keepalive packet: len=%d", len(ka))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for GOST tun keepalive handshake")
	}

	outbound := makeIPv4UDPStubPacket(net.ParseIP("10.0.0.2"), net.ParseIP("8.8.8.8"))
	if err := engine.InjectPacket(outbound); err != nil {
		t.Fatalf("InjectPacket failed: %v", err)
	}

	select {
	case forwarded := <-gotPayload:
		if !bytes.Equal(forwarded, outbound) {
			t.Fatalf("forwarded packet mismatch: got %x want %x", forwarded, outbound)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for injected IPv4 packet at UDP server")
	}

	select {
	case returned := <-pw.ch:
		if !bytes.Equal(returned, outbound) {
			t.Fatalf("returned packet mismatch: got %x want %x", returned, outbound)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for echoed packet at iOS PacketWriter")
	}
}
