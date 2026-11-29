package sources

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// A link the person gives is never read from an address of an internal network (the server's own, the cloud's metadata, a private
// network): the server must not become a way into them (SSRF).

const internalAddress = "Esse endereço é de uma rede interna: só dá para ler sites públicos."

const downloadTime = 5 * time.Minute

// nonPublic are the networks that are not the public internet, besides loopback, private, link-local, multicast and unspecified.
var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
}

// publicIP says the address is of the public internet.
func publicIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() || addr.IsInterfaceLocalMulticast() {
		return false
	}
	for _, prefix := range nonPublic {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

// Public refuses a link to an internal network: an address written as one, a local name, or a name whose addresses are inside one.
// A name that does not resolve here goes on (the reader says it cannot read it).
func (c Config) Public(ctx context.Context, link string) error {
	parsed, err := url.Parse(strings.TrimSpace(link))
	if err != nil || parsed.Hostname() == "" {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if ip := net.ParseIP(host); ip != nil {
		if !publicIP(ip) {
			return said(internalAddress)
		}
		return nil
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || !strings.Contains(host, ".") {
		return said(internalAddress)
	}
	lookup := c.Lookup
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIPAddr
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	addrs, err := lookup(ctx, host)
	if err != nil {
		return nil
	}
	for _, addr := range addrs {
		if !publicIP(addr.IP) {
			return said(internalAddress)
		}
	}
	return nil
}

var errInternal = errors.New(internalAddress)

// guarded is a client that connects only to public addresses (checked at the connection, so a redirect or a name that changes its
// address does not get through).
func (c Config) guarded() *http.Client {
	dialer := &net.Dialer{Timeout: 30 * time.Second}
	if !c.Private {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if ip := net.ParseIP(host); ip == nil || !publicIP(ip) {
				return errInternal
			}
			return nil
		}
	}
	transport := &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 30 * time.Second, ResponseHeaderTimeout: time.Minute, DisableKeepAlives: true}
	return &http.Client{Transport: transport, Timeout: downloadTime, CheckRedirect: func(_ *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("redirecionamentos demais")
		}
		return nil
	}}
}

// Download writes a file kept in a service of its own (the app's Filebin: origin.storedUrl), at most `most` bytes.
func (c Config) Download(ctx context.Context, link string, to io.Writer, most int64) error {
	if !c.Private {
		if err := c.Public(ctx, link); err != nil {
			return err
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return said("A fonte não está mais guardada.")
	}
	response, err := c.guarded().Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errInternal) {
			return said(internalAddress)
		}
		return said("Não deu para baixar o arquivo guardado.")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return said(fmt.Sprintf("Não deu para baixar o arquivo guardado (%d).", response.StatusCode))
	}
	written, err := io.Copy(to, io.LimitReader(response.Body, most+1))
	if err != nil {
		return said("Não deu para baixar o arquivo guardado.")
	}
	if written > most {
		return said(tooBigFile)
	}
	return nil
}

const tooBigFile = "O arquivo é grande demais para ler no servidor."
