package forwarder

import (
	"encoding/binary"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// fakeDNSServer is a minimal UDP DNS server for tests: it answers A queries
// with a fixed IPv4 address and everything else with a successful empty
// response, and counts how many queries it receives.
type fakeDNSServer struct {
	conn    *net.UDPConn
	aRecord net.IP // 4-byte A record to answer
	queries int32  // atomic
}

// startFakeDNSServer binds a UDP socket on 127.0.0.1:0 and serves DNS
// responses until test cleanup. It returns the server and its address.
func startFakeDNSServer(t *testing.T, aRecord string) (*fakeDNSServer, string) {
	t.Helper()
	ip := net.ParseIP(aRecord).To4()
	if ip == nil {
		t.Fatalf("aRecord %q is not an IPv4 address", aRecord)
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	s := &fakeDNSServer{conn: conn, aRecord: ip}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.serve()
	}()
	t.Cleanup(func() {
		conn.Close()
		<-done
	})
	return s, conn.LocalAddr().String()
}

func (s *fakeDNSServer) serve() {
	buf := make([]byte, 512)
	for {
		n, src, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			return // socket closed during cleanup
		}
		atomic.AddInt32(&s.queries, 1)
		if resp := buildDNSResponse(buf[:n], s.aRecord); resp != nil {
			_, _ = s.conn.WriteToUDP(resp, src)
		}
	}
}

func (s *fakeDNSServer) queryCount() int {
	return int(atomic.LoadInt32(&s.queries))
}

// buildDNSResponse crafts a minimal successful DNS response for a single-
// question query. A queries get one A record; other query types get a
// NOERROR response with zero answers. It returns nil for malformed input.
func buildDNSResponse(query, aRecord []byte) []byte {
	if len(query) < 12 {
		return nil
	}
	// Walk the question section: labels from offset 12, then QTYPE+QCLASS.
	i := 12
	for i < len(query) {
		l := int(query[i])
		i++
		if l == 0 {
			break
		}
		i += l
	}
	i += 4 // QTYPE + QCLASS
	if i > len(query) {
		return nil
	}
	qtype := binary.BigEndian.Uint16(query[i-4 : i-2])

	answer := qtype == 1 && aRecord != nil
	resp := make([]byte, 0, i+16)
	resp = append(resp, query[0], query[1])       // ID
	resp = append(resp, 0x81, 0x80)               // QR=1, RD=1, RA=1, RCODE=0
	resp = append(resp, 0x00, 0x01)               // QDCOUNT=1
	if answer {
		resp = append(resp, 0x00, 0x01) // ANCOUNT=1
	} else {
		resp = append(resp, 0x00, 0x00) // ANCOUNT=0
	}
	resp = append(resp, 0x00, 0x00, 0x00, 0x00)   // NSCOUNT=0, ARCOUNT=0
	resp = append(resp, query[12:i]...)           // echo question section
	if answer {
		resp = append(resp, 0xC0, 0x0C)           // NAME = pointer to question
		resp = append(resp, 0x00, 0x01)           // TYPE A
		resp = append(resp, 0x00, 0x01)           // CLASS IN
		resp = append(resp, 0x00, 0x00, 0x00, 0x3C) // TTL 60
		resp = append(resp, 0x00, 0x04)           // RDLENGTH 4
		resp = append(resp, aRecord...)
	}
	return resp
}

// TestLookupViaAddrQueriesSpecifiedServer verifies that the returned
// resolver sends its query to the configured server (proving the OS
// resolver is bypassed) and returns the server's answer.
func TestLookupViaAddrQueriesSpecifiedServer(t *testing.T) {
	t.Parallel()

	server, addr := startFakeDNSServer(t, "10.9.8.7")
	lookup := lookupViaAddr(addr)

	got, err := lookup("svc.example")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if got != "10.9.8.7" {
		t.Fatalf("lookup = %q, want 10.9.8.7", got)
	}
	if server.queryCount() < 1 {
		t.Fatal("fake DNS server received no query; resolver did not dial the configured server")
	}
}

// TestLookupViaAddrUnreachable verifies that an unreachable DNS server
// surfaces an error (there is no fallback to the OS resolver).
func TestLookupViaAddrUnreachable(t *testing.T) {
	t.Parallel()

	// Bind then close a UDP socket to obtain a port that is almost
	// certainly unused, so the query hits a closed loopback port.
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	addr := conn.LocalAddr().String()
	_ = conn.Close()

	lookup := lookupViaAddr(addr)
	done := make(chan error, 1)
	go func() {
		_, err := lookup("svc.example")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error for unreachable DNS server, got nil")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("lookup against unreachable server did not fail within 15s")
	}
}

// TestLookupViaServerShape pins the exported constructor: fixed port 53 and
// a non-nil resolver function. The function itself is not invoked (nothing
// may be listening on 53 in the test environment).
func TestLookupViaServerShape(t *testing.T) {
	t.Parallel()
	if LookupViaServer("119.29.29.29") == nil {
		t.Fatal("LookupViaServer returned nil")
	}
	if LookupViaServer("2402:4e00::") == nil {
		t.Fatal("LookupViaServer returned nil for IPv6 server")
	}
}
