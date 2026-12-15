// Command dashboard serves the read-only catalog locally and optionally to one Tailscale peer.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/storage"
	"lingq_upload/web"
)

func main() {
	path := flag.String("db", ".lingq/analytics.sqlite", "existing local SQLite database")
	port := flag.Int("port", 8765, "HTTP port")
	address := flag.String("tailscale-ip", "", "optional local Tailscale IPv4 address")
	peer := flag.String("peer", "", "single allowed remote Tailscale IPv4 address")
	flag.Parse()
	if flag.NArg() != 0 || *port < 1 || *port > 65535 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := storage.OpenReadOnly(ctx, *path)
	if err != nil {
		log.Fatal(err)
	}
	if err := serve(ctx, *port, *address, *peer, db); err != nil {
		log.Fatal(err)
	}
}

func serve(ctx context.Context, port int, address, peer string, db *storage.Store) error {
	local := dashboard.New(db, web.Handler(db))
	endpoints := map[string]http.Handler{"127.0.0.1": local}
	if address != "" || peer != "" {
		remote, err := peerHandler(address, peer, port, local)
		if err != nil {
			return err
		}
		endpoints[address] = remote
	}
	done := make(chan error, len(endpoints))
	for ip, handler := range endpoints {
		listener, err := net.Listen("tcp4", fmt.Sprintf("%s:%d", ip, port))
		if err != nil {
			return err
		}
		log.Printf("Dashboard listening at http://%s", listener.Addr())
		server := &http.Server{
			Handler:           protected(handler),
			ReadHeaderTimeout: 5 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
		defer server.Close()
		go func() { done <- server.Serve(listener) }()
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return nil
	}
}

func protected(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" && r.Header.Get("Sec-Fetch-Mode") != "navigate" {
			http.Error(w, "cross-site request denied", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// peerHandler checks the socket peer, never client-supplied forwarding headers.
func peerHandler(address, peer string, port int, local http.Handler) (http.Handler, error) {
	tailnet := netip.MustParsePrefix("100.64.0.0/10")
	for _, ip := range []string{address, peer} {
		addr, err := netip.ParseAddr(ip)
		if err != nil || !tailnet.Contains(addr) || address == peer {
			return nil, errors.New("specify distinct Tailscale IPv4 addresses for -tailscale-ip and -peer")
		}
	}
	host := fmt.Sprintf("%s:%d", address, port)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || (client != peer && client != address) || r.Host != host {
			http.Error(w, "access denied", http.StatusForbidden)
			return
		}
		// Forward only validated requests to the loopback-only dashboard handler.
		r.Host = "127.0.0.1"
		local.ServeHTTP(w, r)
	}), nil
}
