// Command dashboard serves the catalog locally and to configured Tailscale devices.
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
	"path"
	"strings"
	"syscall"
	"time"

	"lingq_upload/internal/dashboard"
	"lingq_upload/internal/publishing"
	"lingq_upload/internal/storage"
	"lingq_upload/web"
)

func main() {
	// The dashboard and its SQLite subprocesses have no need for sync credentials.
	if err := os.Unsetenv("APIKey"); err != nil {
		log.Fatal("cannot clear sync credential")
	}
	path := flag.String("db", ".lingq/analytics.sqlite", "existing local SQLite database")
	publishDir := flag.String("publish-dir", "", "enable confirmed course actions using this private worker directory")
	port := flag.Int("port", 8765, "HTTP port")
	address := flag.String("tailscale-ip", "", "optional local Tailscale IPv4 address")
	peers := flag.String("peer", "", "comma-separated Tailscale IPv4 addresses of allowed devices")
	var reviews []string
	flag.Func("review", "private pair review file or directory (repeatable)", func(path string) error {
		if path == "" {
			return errors.New("missing review path")
		}
		reviews = append(reviews, path)
		return nil
	})
	flag.Parse()
	if flag.NArg() != 0 || *port < 1 || *port > 65535 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := storage.OpenReadOnly(ctx, *path)
	if err != nil {
		log.Fatal("cannot open dashboard database; check permissions and schema version")
	}
	var publisher *publishing.Service
	if *publishDir != "" {
		writer, err := storage.Open(ctx, *path)
		if err != nil {
			log.Fatal("cannot open publishing storage")
		}
		publisher, err = publishing.New(writer, *path, *publishDir, os.Getenv("LINGQ_MEDIA_ROOT"))
		if err != nil {
			log.Fatal("invalid dashboard publishing configuration")
		}
	}
	if err := serve(ctx, *port, *address, *peers, db, publisher, reviews...); err != nil {
		log.Fatal(err)
	}
}

func endpointsFor(port int, address, peers string, db *storage.Store, reviews ...string) (map[string]http.Handler, error) {
	return endpointsWithPublisher(port, address, peers, db, nil, reviews...)
}
func endpointsWithPublisher(port int, address, peers string, db *storage.Store, publisher *publishing.Service, reviews ...string) (map[string]http.Handler, error) {
	router := dashboard.New(db, web.HandlerWithPublisher(db, publisher, reviews...))
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Prevent FileServer from resolving encoded dot segments outside /assets/.
		// Also avoid directory listings and index redirects that echo the query.
		if path.Clean(r.URL.Path) != r.URL.Path || r.URL.Path == "/assets" ||
			(strings.HasPrefix(r.URL.Path, "/assets/") && strings.HasSuffix(r.URL.Path, "/index.html")) {
			http.NotFound(w, r)
			return
		}
		router.ServeHTTP(w, r)
	})
	local := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !client.Addr().IsLoopback() ||
			(!matchesHost(r.Host, "127.0.0.1", port) && !matchesHost(r.Host, "localhost", port)) {
			http.Error(w, "access denied", http.StatusForbidden)
			return
		}
		app.ServeHTTP(w, r)
	})
	endpoints := map[string]http.Handler{"127.0.0.1": protected(local)}
	if address != "" || peers != "" {
		remote, err := peerHandler(address, peers, port, app)
		if err != nil {
			return nil, err
		}
		endpoints[address] = protected(remote)
	}
	return endpoints, nil
}

func matchesHost(host, name string, port int) bool {
	return (port == 80 && strings.EqualFold(host, name)) ||
		strings.EqualFold(host, fmt.Sprintf("%s:%d", name, port))
}

// HTTP diagnostics can contain raw requests and panic values.
type serverLog struct{}

func (serverLog) Write(p []byte) (int, error) {
	log.Print("dashboard HTTP server error")
	return len(p), nil
}

func serve(ctx context.Context, port int, address, peers string, db *storage.Store, publisher *publishing.Service, reviews ...string) error {
	endpoints, err := endpointsWithPublisher(port, address, peers, db, publisher, reviews...)
	if err != nil {
		return err
	}
	done := make(chan error, len(endpoints))
	for ip, handler := range endpoints {
		listener, err := net.Listen("tcp4", fmt.Sprintf("%s:%d", ip, port))
		if err != nil {
			return err
		}
		log.Printf("Dashboard listening at http://%s", listener.Addr())
		server := &http.Server{
			Handler:           handler,
			ErrorLog:          log.New(serverLog{}, "", 0),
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
		w.Header().Set("Cache-Control", "no-store")
		// Check the browser's origin before peerHandler rewrites the Host.
		site := r.Header.Values("Sec-Fetch-Site")
		origin := r.Header.Values("Origin")
		// Allow opening a read-only dashboard link from another site. A
		// subresource, API call or iframe cannot use this exception.
		link := r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Mode") == "navigate" &&
			r.Header.Get("Sec-Fetch-Dest") == "document" && !strings.HasPrefix(r.URL.Path, "/api") &&
			!strings.HasPrefix(r.URL.Path, "/assets")
		if len(site) > 1 || (len(site) == 1 && site[0] != "none" && site[0] != "same-origin" && !link) ||
			len(origin) > 1 || (len(origin) == 1 && !strings.EqualFold(origin[0], "http://"+r.Host)) {
			http.Error(w, "cross-site request denied", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// peerHandler checks the socket peer, never client-supplied forwarding headers.
func peerHandler(address, peers string, port int, local http.Handler) (http.Handler, error) {
	tailnet := netip.MustParsePrefix("100.64.0.0/10")
	server, err := netip.ParseAddr(address)
	if err != nil || !tailnet.Contains(server) {
		return nil, errors.New("specify a single Tailscale IPv4 address for -tailscale-ip")
	}
	allowed := map[netip.Addr]bool{server: true}
	for _, ip := range strings.Split(peers, ",") {
		addr, err := netip.ParseAddr(ip)
		if err != nil || !tailnet.Contains(addr) || allowed[addr] {
			return nil, errors.New("specify distinct remote Tailscale IPv4 addresses for -peer, separated by commas")
		}
		allowed[addr] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !allowed[client.Addr()] || !matchesHost(r.Host, address, port) {
			http.Error(w, "access denied", http.StatusForbidden)
			return
		}
		// Forward only validated requests to the loopback-only dashboard handler.
		// protected already validated the original remote Origin and Host.
		if r.Method == http.MethodPost && r.Header.Get("Origin") == "http://"+r.Host {
			r.Header.Set("Origin", "http://127.0.0.1")
		}
		r.Host = "127.0.0.1"
		local.ServeHTTP(w, r)
	}), nil
}
