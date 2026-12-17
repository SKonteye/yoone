package yoone

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
)

var service = dns.MustNewName("_yoone._udp.local.")
var group = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}

const ttl = 36

type Peer struct {
	ID, Name, Platform string
	Addr               netip.AddrPort
}

func (p Peer) Short() string { return strings.ToUpper(p.ID[:min(len(p.ID), 16)]) }

func names(id string) (dns.Name, dns.Name) {
	label := "yoone-" + id[:20]
	return dns.MustNewName(label + "." + service.String()), dns.MustNewName(label + ".local.")
}

func announce(p Peer, life uint32) ([]byte, error) {
	instance, host := names(p.ID)
	rr := func(name dns.Name, b dns.ResourceBody) dns.Resource {
		class := dns.ClassINET
		if name != service {
			class |= 0x8000
		}
		return dns.Resource{Header: dns.ResourceHeader{Name: name, Class: class, TTL: life}, Body: b}
	}
	m := dns.Message{Header: dns.Header{Response: true, Authoritative: true},
		Answers: []dns.Resource{rr(service, &dns.PTRResource{PTR: instance})},
		Additionals: []dns.Resource{
			rr(instance, &dns.SRVResource{Port: p.Addr.Port(), Target: host}),
			rr(instance, &dns.TXTResource{TXT: []string{"v=1", "id=" + p.ID, "name=" + p.Name, "os=" + p.Platform}}),
			rr(host, &dns.AResource{A: p.Addr.Addr().As4()}),
		}}
	return m.Pack()
}

// Yoone publishes a complete DNS-SD record set in one datagram. Only connect
// back to the announcing IP, never a third party named in an unsolicited A RR.
func parsePeer(m dns.Message, src netip.Addr) (Peer, uint32, bool) {
	var p Peer
	if !m.Response || m.Truncated || !src.Is4() || !src.IsGlobalUnicast() && !src.IsLinkLocalUnicast() {
		return p, 0, false
	}
	records := append(m.Answers, m.Additionals...)
	for _, r := range records {
		txt, ok := r.Body.(*dns.TXTResource)
		if !ok {
			continue
		}
		fields := make(map[string]string)
		for _, s := range txt.TXT {
			k, v, _ := strings.Cut(s, "=")
			fields[k] = v
		}
		p = Peer{ID: fields["id"], Name: fields["name"], Platform: fields["os"]}
		if fields["v"] != "1" || !validID(p.ID) || !printable(p.Name, 64) || !printable(p.Platform, 16) {
			continue
		}
		instance, host := names(p.ID)
		if instance != r.Header.Name {
			continue
		}
		life := min(uint32(ttl), r.Header.TTL)
		var ptr, ip bool
		for _, rr := range records {
			switch v := rr.Body.(type) {
			case *dns.PTRResource:
				if rr.Header.Name != service || v.PTR != instance {
					continue
				}
				ptr = true
			case *dns.SRVResource:
				if rr.Header.Name != instance || v.Target != host || v.Port == 0 {
					continue
				}
				p.Addr = netip.AddrPortFrom(src, v.Port)
			case *dns.AResource:
				if rr.Header.Name != host || v.A != src.As4() {
					continue
				}
				ip = true
			default:
				continue
			}
			life = min(life, rr.Header.TTL)
		}
		if ptr && ip && p.Addr.IsValid() {
			return p, life, true
		}
	}
	return Peer{}, 0, false
}

func discover(ctx context.Context, wg *sync.WaitGroup, self Peer, seen func(Peer, uint32)) ([]string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var addrs []string
	var problems []error
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		ips, _ := iface.Addrs()
		for _, ip := range ips {
			prefix, e := netip.ParsePrefix(ip.String())
			if e != nil || !prefix.Addr().Is4() {
				continue
			}
			p := self
			p.Addr = netip.AddrPortFrom(prefix.Addr(), self.Addr.Port())
			c, e := net.ListenMulticastUDP("udp4", &iface, group)
			if e == nil {
				mc := ipv4.NewPacketConn(c)
				if e = mc.SetMulticastInterface(&iface); e == nil {
					e = mc.SetMulticastTTL(255)
				}
				if e == nil {
					e = mc.SetMulticastLoopback(true)
				}
				if e != nil {
					c.Close()
				}
			}
			if e != nil {
				problems = append(problems, fmt.Errorf("%s: %w", iface.Name, e))
				break
			}
			addrs = append(addrs, p.Addr.String())
			wg.Add(1)
			go func() {
				defer wg.Done()
				browse(ctx, c, p, prefix, seen)
			}()
			break
		}
	}
	if len(addrs) == 0 {
		if len(problems) > 0 {
			return nil, errors.Join(problems...)
		}
		return nil, errors.New("no multicast IPv4 interface found")
	}
	return addrs, nil
}

func browse(ctx context.Context, c *net.UDPConn, self Peer, prefix netip.Prefix, seen func(Peer, uint32)) {
	defer c.Close()
	ad, _ := announce(self, ttl)
	goodbye, _ := announce(self, 0)
	query := dns.Message{Questions: []dns.Question{{Name: service, Type: dns.TypePTR, Class: dns.ClassINET}}}
	q, _ := query.Pack()
	c.WriteToUDP(q, group)
	defer c.WriteToUDP(goodbye, group)
	instance, host := names(self.ID)
	wake := context.AfterFunc(ctx, func() { c.SetReadDeadline(time.Now()) })
	defer wake()
	var last time.Time
	var buf [2048]byte
	for ctx.Err() == nil {
		if time.Since(last) >= 12*time.Second {
			c.WriteToUDP(ad, group)
			last = time.Now()
		}
		c.SetReadDeadline(time.Now().Add(time.Second))
		n, src, err := c.ReadFromUDPAddrPort(buf[:])
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return
		}
		if !prefix.Contains(src.Addr()) || src.Port() != 5353 || n == len(buf) {
			continue
		}
		var m dns.Message
		if m.Unpack(buf[:n]) != nil {
			continue
		}
		if m.Response {
			if p, life, ok := parsePeer(m, src.Addr()); ok && p.ID != self.ID {
				seen(p, life)
			}
		} else if time.Since(last) > time.Second {
			for _, q := range m.Questions {
				if q.Name == service || q.Name == instance || q.Name == host {
					c.WriteToUDP(ad, group)
					last = time.Now()
					break
				}
			}
		}
	}
}
